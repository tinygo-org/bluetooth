// SPDX-License-Identifier: BSD-3-Clause

// Package a2dp streams audio to Bluetooth speakers (SBC, or ready-made AAC)
// and plays as a speaker; AVRCP carries buttons and volume.
package a2dp

import (
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/avrcp"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sdp"
)

// MaxBitpool is A2DP's high quality bitpool for 44.1 kHz joint stereo.
const MaxBitpool = 53

// SourceAAC is the AAC offered: AAC LC, 44.1 kHz stereo.
var SourceAAC = avdtp.AAC{
	ObjectTypes: avdtp.AACMPEG2LC | avdtp.AACMPEG4LC,
	Freqs:       avdtp.AACFreq44100,
	Channels:    avdtp.AACStereo,
	Bitrate:     avdtp.AACBitrate,
}

// Source is the audio source side of a host.
type Source struct {
	// XQ asks for SBC XQ (avdtp.ChooseXQ) where taken.
	XQ bool
	// AAC asks for AAC where taken, else SBC; st.Codec says which.
	AAC bool
	// Supervision, if set, is the link supervision timeout asked for, so
	// speakers notice sooner that the source is gone.
	Supervision time.Duration
	// OnSupervision is told when a speaker refused Supervision.
	OnSupervision func(a classic.Addr, err error)

	Host  *hcihost.Host
	Mux   *l2cap.Mux
	AV    *avdtp.Agent
	EP    *avdtp.Endpoint // SBC
	EPAAC *avdtp.Endpoint // AAC
	RC    *avrcp.Agent

	// OnButton is told of a speaker's button presses.
	OnButton func(st *avdtp.Stream, b avrcp.Button)
	// OnVolume is told of a speaker's volume changes (0-127).
	OnVolume func(st *avdtp.Stream, v byte)

	mu      sync.Mutex
	streams map[*l2cap.Link]*avdtp.Stream
}

// NewSource adds an A2DP source with AVRCP to h. Call it before h.Init.
func NewSource(h *hcihost.Host) *Source {
	m := l2cap.New(h)
	m.MTU = 1017
	ep := &avdtp.Endpoint{SEID: 1, Caps: avdtp.Caps{SBC: avdtp.AllSBC, DelayReporting: true}}
	ac := SourceAAC
	aac := &avdtp.Endpoint{SEID: 2, Caps: avdtp.Caps{Codec: avdtp.CodecAAC, AAC: &ac, DelayReporting: true}}
	aac.SetOffered(false) // until AAC is wanted (Stream): a speaker setting up a stream itself mustn't pick it
	s := &Source{Host: h, Mux: m, EP: ep, EPAAC: aac, AV: avdtp.New(m, ep, aac), RC: avrcp.New(m), streams: map[*l2cap.Link]*avdtp.Stream{}}
	s.RC.OnButton = func(rs *avrcp.Session, b avrcp.Button, pressed bool) {
		if f := s.OnButton; f != nil && pressed {
			f(s.streamOn(rs.Link()), b)
		}
	}
	s.RC.OnVolume = func(rs *avrcp.Session, v byte) {
		if f := s.OnVolume; f != nil {
			f(s.streamOn(rs.Link()), v)
		}
	}
	// No controller record: a speaker told we set its volume may stay
	// quiet at its own buttons' maximum.
	sdp.Serve(m,
		sdp.A2DP(0x00010001, false, h.Name),
		sdp.AVRCP(0x00010002, true, sdp.AVRCPPlayer, h.Name), // a speaker's buttons reach us
	)
	return s
}

func (s *Source) streamOn(l *l2cap.Link) *avdtp.Stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streams[l]
}

// Remote is the remote control session with st's speaker, opened if needed.
func (s *Source) Remote(st *avdtp.Stream) (*avrcp.Session, error) {
	return s.RC.Connect(st.Link())
}

// SetVolume sets the speaker's volume (0-127) and returns the one it took.
func (s *Source) SetVolume(st *avdtp.Stream, v byte) (byte, error) {
	rs, err := s.Remote(st)
	if err != nil {
		return 0, err
	}
	return rs.SetVolume(v)
}

// remote opens remote control for a new stream and follows its volume.
func (s *Source) remote(st *avdtp.Stream) {
	s.mu.Lock()
	s.streams[st.Link()] = st
	s.mu.Unlock()
	st.OnDone(func() {
		s.mu.Lock()
		if s.streams[st.Link()] == st {
			delete(s.streams, st.Link())
		}
		s.mu.Unlock()
	})
	rs, err := s.Remote(st)
	if err != nil {
		return // not every speaker has remote control
	}
	if rs.HasVolume() {
		if v, err := rs.WatchVolume(); err == nil && s.OnVolume != nil {
			s.OnVolume(st, v)
		}
	}
}

// Speakers lists the audio devices found within d.
func (s *Source) Speakers(d time.Duration) ([]classic.Device, error) {
	ds, err := s.Host.Inquiry(d)
	var out []classic.Device
	for _, x := range ds {
		if x.Audio() {
			out = append(out, x)
		}
	}
	return out, err
}

// ErrNoSink means the device takes no A2DP audio.
var ErrNoSink = errors.New("a2dp: the device doesn't play Bluetooth audio")

// ErrSinkBusy means the speaker's end points are all in use.
var ErrSinkBusy = errors.New("a2dp: the speaker's audio is in use")

// Connect connects to (pairing if needed) the speaker at a and starts a
// stream. A speaker calling us at the same moment has its link and stream
// taken over.
func (s *Source) Connect(a classic.Addr) (*avdtp.Stream, error) {
	st, err := s.connect(a)
	if err == hcihost.Status(0x0B) || err == hcihost.Status(0x23) {
		// Both sides connected at once: retry onto the speaker's link.
		time.Sleep(time.Duration(200+time.Now().UnixNano()%300) * time.Millisecond)
		st, err = s.connect(a)
	}
	return st, err
}

func (s *Source) connect(a classic.Addr) (*avdtp.Stream, error) {
	c, err := s.Host.Connect(a)
	if err != nil {
		return nil, err
	}
	if err := c.Secure(); err != nil {
		c.Close()
		return nil, err
	}
	if s.Supervision > 0 {
		err := c.SetSupervisionTimeout(s.Supervision)
		if err != nil {
			// Only the central may set it.
			if err = c.TakeCentral(); err == nil {
				err = c.SetSupervisionTimeout(s.Supervision)
			}
		}
		if err != nil && s.OnSupervision != nil {
			s.OnSupervision(a, err)
		}
	}
	l := s.Mux.Link(c)
	if l == nil {
		return nil, hcihost.ErrLinkGone
	}
	if recs, err := sdp.Find(l, sdp.UUIDAudioSink); err == nil && len(recs) == 0 {
		c.Close()
		return nil, ErrNoSink
	}
	sess, err := s.AV.Connect(l)
	if err != nil {
		c.Close()
		return nil, err
	}
	st, err := s.Stream(sess)
	if err != nil {
		sess.Close()
		c.Close()
		return nil, err
	}
	return st, nil
}

// adoptWait is how long a speaker's own stream setup may take.
const adoptWait = 4 * time.Second

// adopt starts the stream the speaker set up itself, if any.
func (s *Source) adopt(sess *avdtp.Session) (*avdtp.Stream, error) {
	st := sess.Stream()
	if st == nil {
		return nil, nil
	}
	if err := st.WaitOpen(adoptWait); err != nil {
		return nil, err
	}
	if err := st.Start(); err != nil {
		st.Close()
		return nil, err
	}
	go s.remote(st)
	return st, nil
}

// Stream sets up and starts a stream on sess: AAC if wanted and taken, else SBC.
func (s *Source) Stream(sess *avdtp.Session) (*avdtp.Stream, error) {
	s.EPAAC.SetOffered(s.AAC)
	// A speaker busy setting up its own stream is asked again for a while.
	deadline := time.Now().Add(adoptWait)
	for {
		st, err := s.stream(sess)
		if err != ErrSinkBusy || time.Now().After(deadline) {
			return st, err
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func (s *Source) stream(sess *avdtp.Session) (*avdtp.Stream, error) {
	if st, err := s.adopt(sess); st != nil || err != nil {
		return st, err // the speaker set one up itself
	}
	eps, err := sess.Discover()
	if err != nil {
		return nil, err
	}
	type sink struct {
		seid byte
		caps avdtp.Caps
	}
	var lastErr error = ErrNoSink
	var sinks []sink
	for _, r := range eps {
		if r.Sink && r.Audio && r.InUse && lastErr == ErrNoSink {
			lastErr = ErrSinkBusy
		}
		if !r.Sink || !r.Audio || r.InUse {
			continue
		}
		caps, ok, err := sess.Capabilities(r.SEID)
		if err != nil {
			lastErr = err
			continue
		}
		if ok {
			sinks = append(sinks, sink{r.SEID, caps})
		}
	}
	for _, codec := range [2]byte{avdtp.CodecAAC, avdtp.CodecSBC} {
		if codec == avdtp.CodecAAC && !s.AAC {
			continue
		}
		for _, k := range sinks {
			if k.caps.Codec != codec {
				continue
			}
			var st *avdtp.Stream
			if codec == avdtp.CodecAAC {
				var cfg avdtp.AAC
				if cfg, err = avdtp.ChooseAAC(*k.caps.AAC, avdtp.AACBitrate); err == nil {
					st, err = sess.ConfigureAAC(s.EPAAC, k.seid, cfg, k.caps.DelayReporting)
				}
			} else {
				choose := avdtp.Choose
				if s.XQ {
					choose = avdtp.ChooseXQ
				}
				var cfg avdtp.SBC
				if cfg, err = choose(k.caps.SBC, MaxBitpool); err == nil {
					st, err = sess.Configure(s.EP, k.seid, cfg, k.caps.DelayReporting)
				}
			}
			if err != nil {
				if err == avdtp.Error(0x13) {
					// The speaker set up its own stream meanwhile. Its setup
					// can arrive after this answer, so ask again if not yet.
					if sess.Stream() != nil {
						return s.adopt(sess)
					}
					return nil, ErrSinkBusy
				}
				lastErr = err
				continue
			}
			if err := st.Start(); err != nil {
				st.Close()
				return nil, err
			}
			go s.remote(st)
			return st, nil
		}
	}
	return nil, lastErr
}
