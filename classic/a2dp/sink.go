// SPDX-License-Identifier: BSD-3-Clause

package a2dp

import (
	"errors"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/avrcp"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sdp"
)

// ErrNoSource means the device has no free audio source end point.
var ErrNoSource = errors.New("a2dp: no audio source to play from")

// SinkSBC is the SBC a Sink takes: 44.1 or 48 kHz, any mode, up to MaxBitpool.
var SinkSBC = avdtp.SBC{
	Freqs:      avdtp.Freq44100 | avdtp.Freq48000,
	Modes:      0x0F,
	Blocks:     0xF0,
	Subbands:   0x0C,
	Alloc:      0x03,
	MinBitpool: 2,
	MaxBitpool: MaxBitpool,
}

// Sink is the speaker side of a host. It takes SBC and hands the frames on
// undecoded (avdtp.Stream.Read).
type Sink struct {
	Host *hcihost.Host
	Mux  *l2cap.Mux
	AV   *avdtp.Agent
	EP   *avdtp.Endpoint   // the first of EPs
	EPs  []*avdtp.Endpoint // one per source that may be connected at once
	RC   *avrcp.Agent

	// OnStream is called in its own goroutine for each stream a source
	// starts; it reads until the stream stops. OnStop is told when it stops,
	// on a goroutine shared with other short callbacks: it must return soon.
	OnStream func(st *avdtp.Stream)
	OnStop   func(st *avdtp.Stream)
	// OnVolume is told the volume a source sets (0-127).
	OnVolume func(v byte)
}

// NewSink adds an A2DP sink with AVRCP to h. Call it before h.Init.
func NewSink(h *hcihost.Host) *Sink { return NewSinkFor(h, 1) }

// NewSinkFor is NewSink with end points for up to sources sources at once.
func NewSinkFor(h *hcihost.Host, sources int) *Sink {
	m := l2cap.New(h)
	m.MTU = 895 // 2-DH5's payload, less the headers: one radio packet each
	// Reuse the receive buffers, so the media stream does not allocate.
	m.Queue = sinkQueue
	m.RxSlots = sinkRxSlots
	h.Class = classic.ClassLoudspeaker
	h.Services = []uint16{0x110B, 0x110E} // Audio Sink, A/V Remote Control
	if len(h.PINs) == 0 {
		// Common fixed PINs for devices without simple pairing.
		h.PINs = []string{"0000", "1234", "8888", "1111"}
	}
	s := &Sink{Host: h, Mux: m}
	for i := 0; i < max(sources, 1); i++ {
		ep := &avdtp.Endpoint{SEID: byte(1 + i), Sink: true, Caps: avdtp.Caps{SBC: SinkSBC, DelayReporting: true}}
		ep.OnStart = func(st *avdtp.Stream) {
			if f := s.OnStream; f != nil {
				f(st)
			}
		}
		ep.OnStop = func(st *avdtp.Stream) {
			if f := s.OnStop; f != nil {
				f(st)
			}
		}
		s.EPs = append(s.EPs, ep)
	}
	s.EP = s.EPs[0]
	s.AV = avdtp.New(m, s.EPs...)
	s.RC = avrcp.New(m)
	s.RC.OnSetVolume = func(v byte) {
		if f := s.OnVolume; f != nil {
			f(v)
		}
	}
	sdp.Serve(m,
		sdp.A2DP(0x00010001, true, h.Name),
		sdp.AVRCP(0x00010002, true, sdp.AVRCPMonitor, h.Name), // sources set our volume
	)
	return s
}

// sourceWait is how long a called-back source may take to set up its own stream.
const sourceWait = 4 * time.Second

// Connect calls a paired source back and sets up a stream if the source
// doesn't within sourceWait (some wait to be asked). OnStream is told
// either way; the stream is nil if the source started its own meanwhile.
func (s *Sink) Connect(a classic.Addr) (*avdtp.Stream, error) {
	c, err := s.Host.Connect(a)
	if err != nil {
		return nil, err
	}
	if err := c.Secure(); err != nil {
		c.Close()
		return nil, err
	}
	l := s.Mux.Link(c)
	if l == nil {
		return nil, hcihost.ErrLinkGone
	}
	deadline := time.Now().Add(sourceWait)
	for time.Now().Before(deadline) {
		if sess := s.AV.SessionOn(l); sess != nil && sess.Stream() != nil {
			return s.take(sess.Stream())
		}
		time.Sleep(200 * time.Millisecond)
	}
	sess, err := s.AV.Connect(l)
	if err != nil {
		return nil, err
	}
	if st := sess.Stream(); st != nil {
		return s.take(st)
	}
	eps, err := sess.Discover()
	if err != nil {
		return nil, err
	}
	var lastErr error = ErrNoSource
	for _, r := range eps {
		if r.Sink || !r.Audio || r.InUse {
			continue
		}
		caps, ok, err := sess.Capabilities(r.SEID)
		if err != nil {
			lastErr = err
			continue
		}
		if !ok || caps.Codec != avdtp.CodecSBC {
			continue
		}
		cfg, err := avdtp.Choose(caps.SBC, s.EP.Caps.SBC.MaxBitpool)
		if err != nil {
			lastErr = err
			continue
		}
		var st *avdtp.Stream
		err = avdtp.Error(0x13) // no end point of ours free
		for _, ep := range s.EPs {
			if st, err = sess.Configure(ep, r.SEID, cfg, caps.DelayReporting); err == nil || sess.Stream() != nil {
				break
			}
		}
		if err != nil {
			if sess.Stream() != nil {
				return s.take(sess.Stream()) // it set one up meanwhile
			}
			lastErr = err
			continue
		}
		if err := st.Start(); err != nil {
			st.Close()
			return nil, err
		}
		return st, nil
	}
	return nil, lastErr
}

// take starts the source's own stream unless the source does.
func (s *Sink) take(st *avdtp.Stream) (*avdtp.Stream, error) {
	if err := st.WaitOpen(sourceWait); err != nil {
		return nil, err
	}
	time.Sleep(time.Second) // the source's own start, when it sends one
	if st.Streaming() {
		return nil, nil
	}
	if err := st.Start(); err != nil {
		return nil, err
	}
	return st, nil
}
