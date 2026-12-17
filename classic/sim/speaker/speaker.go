// SPDX-License-Identifier: BSD-3-Clause

// Package speaker is a simulated speaker on sim's air. It plays SBC (or
// AAC) in real time, counts underruns and keeps every frame.
package speaker

import (
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/avrcp"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sdp"
	"tinygo.org/x/bluetooth/classic/sim"
)

// Speaker is one simulated speaker.
type Speaker struct {
	Host *hcihost.Host
	Ctrl *sim.Controller
	Keys classic.MemKeys
	// AV is its AVDTP; AV.Old makes it answer like an older speaker.
	AV *avdtp.Agent
	// RC is its remote control; nil with NoRemote.
	RC *avrcp.Agent
	// Mux is its L2CAP.
	Mux *l2cap.Mux

	sbcEP *avdtp.Endpoint
	// Buffer is how much it holds before playing, and its reported delay.
	Buffer time.Duration

	mu         sync.Mutex
	stats      Stats
	frames     []byte
	aac        [][]byte
	playing    bool
	startedAt  time.Time
	firstAt    time.Time     // when the stream's first packet came
	base       time.Duration // audio played before startedAt
	streamBase time.Duration // base when the stream started
	recvd      time.Duration // audio received
	total      time.Duration // audio received, all streams
	lastSeq    uint16
	streams    int
	segs       []Segment
	link       *l2cap.Link // to the source, while streaming
	stop       func()
}

// Segment is a stretch played without running dry: from At, the audio from Pos on.
type Segment struct {
	At  time.Time
	Pos time.Duration
}

// Stats is what the speaker counted.
type Stats struct {
	Streams   int           // streams started
	Packets   int           // media packets
	Frames    int           // SBC frames, or AAC ones
	Lost      int           // packets missing (sequence gaps)
	Underruns int           // times the buffer ran dry
	Silence   time.Duration // how long it played nothing, mid-stream
	Codec     byte          // of the last stream: avdtp.CodecSBC or CodecAAC
	Config    avdtp.SBC     // of the last SBC stream
	AAC       avdtp.AAC     // of the last AAC stream
	Started   bool          // it has played something
}

// SinkAAC is the AAC a speaker made with NewAAC takes.
var SinkAAC = avdtp.AAC{
	ObjectTypes: avdtp.AACMPEG2LC | avdtp.AACMPEG4LC,
	Freqs:       avdtp.AACFreq44100 | avdtp.AACFreq48000,
	Channels:    avdtp.AACMono | avdtp.AACStereo,
	VBR:         true,
	Bitrate:     320000,
}

// New puts an SBC speaker at addr on the air, ready to pair.
func New(air *sim.Air, addr classic.Addr, name string) (*Speaker, error) {
	return newSpeaker(air, addr, name, false)
}

// NewAAC is New for a speaker that takes AAC (SinkAAC) as well as SBC.
func NewAAC(air *sim.Air, addr classic.Addr, name string) (*Speaker, error) {
	return newSpeaker(air, addr, name, true)
}

func newSpeaker(air *sim.Air, addr classic.Addr, name string, withAAC bool) (*Speaker, error) {
	s := &Speaker{Ctrl: air.Controller(addr), Keys: classic.MemKeys{}, Buffer: 150 * time.Millisecond}
	h, stop, err := simhost.Begin(s.Ctrl, s.Keys)
	if err != nil {
		return nil, err
	}
	s.stop = stop
	h.Name = name
	h.Class = 0x240414 // rendering, audio; loudspeaker
	h.Discoverable = true
	s.Host = h
	m := l2cap.New(h)
	m.MTU = 895
	caps := avdtp.SBC{
		Freqs:      avdtp.Freq44100 | avdtp.Freq48000,
		Modes:      0x0F,
		Blocks:     0xF0,
		Subbands:   0x0C,
		Alloc:      0x03,
		MinBitpool: 2,
		MaxBitpool: 53,
	}
	ep := &avdtp.Endpoint{SEID: 1, Sink: true, Caps: avdtp.Caps{SBC: caps, DelayReporting: true}}
	ep.OnStart = s.play
	s.sbcEP = ep
	s.Mux = m
	eps := []*avdtp.Endpoint{ep}
	if withAAC {
		a := SinkAAC
		e := &avdtp.Endpoint{SEID: 2, Sink: true, Caps: avdtp.Caps{Codec: avdtp.CodecAAC, AAC: &a, DelayReporting: true}}
		e.OnStart = s.play
		eps = append(eps, e)
	}
	s.AV = avdtp.New(m, eps...)
	s.RC = avrcp.New(m)
	s.RC.OnSetVolume = func(byte) {}
	sdp.Serve(m,
		sdp.A2DP(0x00010001, true, name),
		sdp.AVRCP(0x00010002, true, sdp.AVRCPMonitor, name), // its volume
		sdp.AVRCP(0x00010003, false, sdp.AVRCPPlayer, name)) // its buttons
	if err := h.Init(); err != nil {
		stop()
		return nil, err
	}
	return s, nil
}

// Call acts like a speaker switched on: it calls the source at a and sets
// up an SBC stream for it to start.
func (s *Speaker) Call(a classic.Addr) error {
	c, err := s.Host.Connect(a)
	if err != nil {
		return err
	}
	if err := c.Secure(); err != nil {
		return err
	}
	l := s.Mux.Link(c)
	if l == nil {
		return hcihost.ErrLinkGone
	}
	sess, err := s.AV.Connect(l)
	if err != nil {
		return err
	}
	eps, err := sess.Discover()
	if err != nil {
		return err
	}
	for _, r := range eps {
		if r.Sink || !r.Audio || r.InUse {
			continue
		}
		caps, ok, err := sess.Capabilities(r.SEID)
		if err != nil || !ok || caps.Codec != avdtp.CodecSBC {
			continue
		}
		cfg, err := avdtp.Choose(caps.SBC, s.sbcEP.Caps.SBC.MaxBitpool)
		if err != nil {
			return err
		}
		_, err = sess.Configure(s.sbcEP, r.SEID, cfg, caps.DelayReporting)
		return err
	}
	return errors.New("speaker: the source has no SBC end point free")
}

// Volume is its volume (0-127).
func (s *Speaker) Volume() byte { return s.RC.Volume() }

// Knob turns its volume knob to v.
func (s *Speaker) Knob(v byte) { s.RC.SetVolume(v) }

// Press presses one of its buttons, to the source it plays from.
func (s *Speaker) Press(b avrcp.Button) error {
	s.mu.Lock()
	l := s.link
	s.mu.Unlock()
	if l == nil {
		return avrcp.ErrClosed
	}
	rs, err := s.RC.Connect(l)
	if err != nil {
		return err
	}
	return rs.Press(b)
}

// Close turns the speaker off.
func (s *Speaker) Close() { s.stop() }

// Stats is what it counted so far.
func (s *Speaker) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}

// Segments says when it played what; see Heard.
func (s *Speaker) Segments() []Segment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Segment(nil), s.segs...)
}

// Heard is when the audio at position p of all it received was heard.
func (s *Speaker) Heard(p time.Duration) (time.Time, bool) {
	segs := s.Segments()
	for i := len(segs) - 1; i >= 0; i-- {
		if segs[i].Pos <= p {
			return segs[i].At.Add(p - segs[i].Pos), true
		}
	}
	return time.Time{}, false
}

// SBC is every frame it got, back to back.
func (s *Speaker) SBC() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.frames...)
}

// AAC is every AAC frame it got (LATM AudioMuxElements), in order.
func (s *Speaker) AAC() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.aac...)
}

// play takes in a stream while it plays.
func (s *Speaker) play(st *avdtp.Stream) {
	st.SinkDelay = s.Buffer
	var frameDur time.Duration
	if st.Codec == avdtp.CodecAAC {
		frameDur = 1024 * time.Second / time.Duration(st.AAC.SampleRate())
	} else {
		codec := st.Config.Codec(int(st.Config.MaxBitpool))
		frameDur = time.Duration(codec.FrameSamples()) * time.Second / time.Duration(codec.SampleRate)
	}
	s.mu.Lock()
	s.link = st.Link()
	s.stats.Streams++
	s.stats.Codec = st.Codec
	if st.Codec == avdtp.CodecAAC {
		s.stats.AAC = st.AAC
	} else {
		s.stats.Config = st.Config
	}
	s.playing = false
	s.base = s.total
	s.streamBase = s.total
	s.recvd = s.total
	first := true
	s.mu.Unlock()
	for st.Streaming() {
		m, err := st.Read(200 * time.Millisecond)
		if err != nil {
			select {
			case <-st.Done():
				return
			default:
				continue // nothing for a while: a pause, or a jam
			}
		}
		now := time.Now()
		s.mu.Lock()
		s.stats.Packets += m.Packets
		s.stats.Frames += m.N
		if !first && m.Seq != s.lastSeq+1 {
			s.stats.Lost += int(m.Seq - s.lastSeq - 1)
		}
		if first {
			s.firstAt = now
		}
		first = false
		s.lastSeq = m.Seq + uint16(m.Packets) - 1
		if st.Codec == avdtp.CodecAAC {
			s.aac = append(s.aac, append([]byte(nil), m.Frames...))
		} else {
			s.frames = append(s.frames, m.Frames...)
		}
		if s.playing {
			if pos := s.base + now.Sub(s.startedAt); pos > s.recvd {
				// Ran dry before this packet came.
				s.stats.Underruns++
				s.stats.Silence += pos - s.recvd
				s.playing = false
				s.base = s.recvd
			}
		}
		s.recvd += time.Duration(m.N) * frameDur
		s.total = s.recvd
		if !s.playing && s.recvd-s.base >= s.Buffer {
			// Full: start Buffer after the first packet, or at once after running dry.
			s.playing = true
			s.startedAt = now
			if s.base == s.streamBase { // not run dry yet
				if at := s.firstAt.Add(s.Buffer); at.After(now) {
					s.startedAt = at
				}
			}
			s.stats.Started = true
			s.segs = append(s.segs, Segment{At: s.startedAt, Pos: s.base})
		}
		s.mu.Unlock()
	}
}
