// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic/internal/later"
	"tinygo.org/x/bluetooth/classic/l2cap"
)

type state int

const (
	stateConfigured state = iota
	stateOpening          // opened, waiting for the media channel
	stateOpen
	stateStreaming
	stateClosed
)

// Stream is a configured stream between one of our end points and a remote one.
type Stream struct {
	// Codec is CodecSBC or CodecAAC.
	Codec byte
	// Config is the agreed SBC configuration.
	Config SBC
	// AAC is the agreed AAC configuration.
	AAC AAC

	s              *Session
	local          *Endpoint
	remote         byte
	delayReporting bool

	mu        sync.Mutex
	state     state
	media     *l2cap.Channel
	opened    chan struct{}
	done      chan struct{}
	onDone    []func()
	delay     time.Duration
	haveDelay bool

	txMu sync.Mutex
	tx   []byte
	seq  uint16

	aac aacRx // sink only

	// SinkDelay is the delay our sink reports.
	SinkDelay time.Duration
}

func newStream(s *Session, local *Endpoint, remote byte, c Caps, delay bool) *Stream {
	st := &Stream{
		Codec:          c.Codec,
		Config:         c.SBC,
		s:              s,
		local:          local,
		remote:         remote,
		delayReporting: delay,
		opened:         make(chan struct{}),
		done:           make(chan struct{}),
		SinkDelay:      150 * time.Millisecond,
	}
	if c.Codec == CodecAAC && c.AAC != nil {
		st.AAC = *c.AAC
	}
	return st
}

// caps is the agreed configuration as capabilities.
func (st *Stream) caps() Caps {
	c := Caps{Codec: st.Codec, SBC: st.Config, DelayReporting: st.delayReporting}
	if st.Codec == CodecAAC {
		a := st.AAC
		c.AAC = &a
	}
	return c
}

// Done is closed when the stream ends.
func (st *Stream) Done() <-chan struct{} { return st.done }

// Endpoint is our end point.
func (st *Stream) Endpoint() *Endpoint { return st.local }

// Link is the stream's link.
func (st *Stream) Link() *l2cap.Link { return st.s.Link() }

// Delay is the speaker's reported delay; ok is false until it reports one.
func (st *Stream) Delay() (time.Duration, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.delay, st.haveDelay
}

// MTU is the largest media packet the speaker takes.
func (st *Stream) MTU() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.media == nil {
		return 0
	}
	return st.media.RemoteMTU
}

func (st *Stream) setState(from, to state) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.state != from {
		return false
	}
	st.state = to
	return true
}

func (st *Stream) isState(s state) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.state == s
}

// mediaOpen takes the media channel once the stream is open.
func (st *Stream) mediaOpen(ch *l2cap.Channel) bool {
	st.mu.Lock()
	if st.state != stateOpening || st.media != nil {
		st.mu.Unlock()
		return false
	}
	st.media = ch
	st.state = stateOpen
	ch.SetLossy(true) // audio: dropped rather than queued in new buffers when the reader is behind
	close(st.opened)
	st.mu.Unlock()
	// Closing the media channel ends the stream.
	ch.OnClose(st.teardown)
	return true
}

func (st *Stream) started() {
	if f := st.local.OnStart; f != nil {
		go f(st)
	}
}

func (st *Stream) stopped() {
	if f := st.local.OnStop; f != nil {
		later.Run(func() { f(st) })
	}
}

// forget drops a stream that never got configured.
func (st *Stream) forget() {
	st.s.mu.Lock()
	if st.s.stream == st {
		st.s.stream = nil
	}
	st.s.mu.Unlock()
	st.local.release()
	st.mu.Lock()
	st.state = stateClosed
	st.mu.Unlock()
	st.closeDone()
}

func (st *Stream) closeDone() {
	st.mu.Lock()
	defer st.mu.Unlock()
	select {
	case <-st.done:
	default:
		close(st.done)
		for _, f := range st.onDone {
			later.Run(f)
		}
		st.onDone = nil
	}
}

// OnDone calls f on a shared goroutine once the stream has ended (or now).
// Saves a waiting goroutine's stack. f must return soon.
func (st *Stream) OnDone(f func()) {
	st.mu.Lock()
	defer st.mu.Unlock()
	select {
	case <-st.done:
		later.Run(f)
	default:
		st.onDone = append(st.onDone, f)
	}
}

// teardown ends the stream on our side.
func (st *Stream) teardown() {
	st.mu.Lock()
	was := st.state
	st.state = stateClosed
	media := st.media
	st.media = nil
	st.mu.Unlock()
	if was == stateClosed {
		return
	}
	st.forget()
	if media != nil {
		later.Run(func() { media.Close() })
	}
	if was == stateStreaming {
		st.stopped()
	}
}

// WaitOpen waits up to d for the media channel (streams the other side set up).
func (st *Stream) WaitOpen(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-st.opened:
		return nil
	case <-st.done:
		return ErrClosed
	case <-t.C:
		return ErrClosed
	}
}

// Start starts the stream.
func (st *Stream) Start() error {
	if !st.isState(stateOpen) {
		if st.isState(stateStreaming) {
			return nil
		}
		return ErrClosed
	}
	if _, err := st.s.request(nil, sigStart, st.remote<<2); err != nil {
		if st.isState(stateStreaming) {
			return nil // the other side started it meanwhile
		}
		return err
	}
	if st.setState(stateOpen, stateStreaming) {
		st.started()
	}
	return nil
}

// Suspend pauses the stream.
func (st *Stream) Suspend() error {
	if !st.isState(stateStreaming) {
		return nil
	}
	if _, err := st.s.request(nil, sigSuspend, st.remote<<2); err != nil {
		if st.isState(stateOpen) {
			return nil // the other side suspended it meanwhile
		}
		return err
	}
	if st.setState(stateStreaming, stateOpen) {
		st.stopped()
	}
	return nil
}

// Close ends the stream.
func (st *Stream) Close() error {
	if st.isState(stateClosed) {
		return nil
	}
	_, err := st.s.request(nil, sigClose, st.remote<<2)
	st.teardown()
	return err
}

// Streaming reports whether the stream is playing.
func (st *Stream) Streaming() bool { return st.isState(stateStreaming) }

// reportDelay sends our delay report (sink).
func (st *Stream) reportDelay() {
	d := uint16(st.SinkDelay / (100 * time.Microsecond))
	_, _ = st.s.request(nil, sigDelayReport, st.remote<<2, byte(d>>8), byte(d))
}

var (
	errNotStreaming = errors.New("avdtp: the stream isn't playing")
	errTooMany      = errors.New("avdtp: at most 15 frames go in a packet")
	errNotAAC       = errors.New("avdtp: the stream isn't AAC")
	errEmpty        = errors.New("avdtp: nothing to send")
)

const rtpHeader = 12

// mediaHeader is the RTP header plus SBC's one-byte header.
const mediaHeader = rtpHeader + 1

// MediaRoom is how many bytes of SBC frames fit in one media packet.
func (st *Stream) MediaRoom() int { return st.MTU() - mediaHeader }

// Send sends n SBC frames in one packet; ts is the sample count at the first.
func (st *Stream) Send(frames []byte, n int, ts uint32) error {
	if n < 1 || n > 15 {
		return errTooMany
	}
	st.mu.Lock()
	media, streaming := st.media, st.state == stateStreaming
	st.mu.Unlock()
	if !streaming || media == nil {
		return errNotStreaming
	}
	if media.RemoteMTU < mediaHeader+len(frames) {
		return l2cap.ErrTooBig
	}
	st.txMu.Lock()
	defer st.txMu.Unlock()
	if cap(st.tx) < mediaHeader+len(frames) {
		st.tx = make([]byte, 0, media.RemoteMTU)
	}
	b := st.rtp(ts, false)
	b = append(b, byte(n))
	b = append(b, frames...)
	return media.Send(b)
}

// rtp starts the next packet in st.tx (held).
func (st *Stream) rtp(ts uint32, mark bool) []byte {
	b := st.tx[:rtpHeader]
	b[0] = 0x80 // RTP version 2
	b[1] = 96   // dynamic payload type
	if mark {
		b[1] |= 0x80
	}
	b[2], b[3] = byte(st.seq>>8), byte(st.seq)
	b[4], b[5], b[6], b[7] = byte(ts>>24), byte(ts>>16), byte(ts>>8), byte(ts)
	b[8], b[9], b[10], b[11] = 0, 0, 0, 1 // source
	st.seq++
	return b
}

// MediaRoomAAC is how many bytes of an AAC frame fit in one packet.
func (st *Stream) MediaRoomAAC() int { return st.MTU() - rtpHeader }

// SendAAC sends one LATM AudioMuxElement (with StreamMuxConfig) at ts.
// Larger frames are split, same timestamp, marker on the last (RFC 3016).
func (st *Stream) SendAAC(element []byte, ts uint32) error {
	if st.Codec != CodecAAC {
		return errNotAAC
	}
	if len(element) == 0 {
		return errEmpty
	}
	st.mu.Lock()
	media, streaming := st.media, st.state == stateStreaming
	st.mu.Unlock()
	if !streaming || media == nil {
		return errNotStreaming
	}
	room := media.RemoteMTU - rtpHeader
	if room < 1 {
		return l2cap.ErrTooBig
	}
	st.txMu.Lock()
	defer st.txMu.Unlock()
	if cap(st.tx) < rtpHeader+min(len(element), room) {
		st.tx = make([]byte, 0, media.RemoteMTU)
	}
	for len(element) > 0 {
		n := min(len(element), room)
		b := st.rtp(ts, n == len(element))
		b = append(b, element[:n]...)
		if err := media.Send(b); err != nil {
			return err
		}
		element = element[n:]
	}
	return nil
}

// Media is one received packet; for AAC, one reassembled frame.
type Media struct {
	Seq     uint16 // of its first packet
	TS      uint32
	N       int    // frames
	Frames  []byte // back to back; an AAC frame is an AudioMuxElement
	Packets int    // packets it came in (1 for SBC)
}

// Read waits up to d for the next packet, or AAC frame (sink only).
// Frames is valid until the next Read.
func (st *Stream) Read(d time.Duration) (Media, error) {
	select {
	case <-st.opened:
	case <-st.done:
		return Media{}, ErrClosed
	}
	st.mu.Lock()
	media := st.media
	st.mu.Unlock()
	if media == nil {
		return Media{}, ErrClosed
	}
	if m, ok := st.aac.waiting(); ok {
		return m, nil
	}
	for {
		p, err := media.Read(d)
		if err != nil {
			select {
			case <-media.Closed():
				// Media channel gone: end the stream now, or a reader looping on
				// Streaming spins without letting teardown run (cooperative scheduler).
				st.teardown()
				return Media{}, ErrClosed
			default:
			}
			return Media{}, err
		}
		if len(p) < mediaHeader || p[0]>>6 != 2 {
			continue
		}
		hl := 12 + 4*int(p[0]&0x0F) // contributing sources
		if len(p) < hl+1 {
			continue
		}
		seq := uint16(p[2])<<8 | uint16(p[3])
		ts := uint32(p[4])<<24 | uint32(p[5])<<16 | uint32(p[6])<<8 | uint32(p[7])
		if st.Codec != CodecAAC {
			return Media{Seq: seq, TS: ts, N: int(p[hl] & 0x0F), Frames: p[hl+1:], Packets: 1}, nil
		}
		if m, ok := st.aac.add(seq, ts, p[1]&0x80 != 0, p[hl:]); ok {
			return m, nil
		}
	}
}

// maxAACFrame is above the 6144 bits per channel an AAC frame takes (ISO/IEC 14496-3).
const maxAACFrame = 4096

// aacRx puts AAC frames back together (RFC 3016, section 5.1). Some senders
// never set the marker, so a new timestamp also ends a frame.
type aacRx struct {
	buf, spare []byte
	n          int // packets in buf
	seq        uint16
	ts         uint32
	last       uint16 // the last packet's sequence number
	any        bool   // a packet came
	skip       bool   // drop packets of the frame at skipTS
	skipTS     uint32
	ready      bool // buf holds a whole frame not yet returned
}

// waiting returns a frame that ended in the same packet as the one before it.
func (r *aacRx) waiting() (Media, bool) {
	if !r.ready {
		return Media{}, false
	}
	r.ready = false
	return r.frame(), true
}

func (r *aacRx) frame() Media {
	m := Media{Seq: r.seq, TS: r.ts, N: 1, Frames: r.buf, Packets: r.n}
	r.n = 0
	return m
}

// add takes one packet and returns a frame when one ends.
func (r *aacRx) add(seq uint16, ts uint32, mark bool, p []byte) (Media, bool) {
	if r.any && seq != r.last+1 {
		// Lost packet: drop the frame it was in.
		r.n, r.skip, r.skipTS = 0, true, ts
	}
	r.last, r.any = seq, true
	if r.skip {
		if ts == r.skipTS {
			r.skip = !mark
			return Media{}, false
		}
		r.skip = false
	}
	var m Media
	done := false
	if r.n > 0 && ts != r.ts {
		// The last frame ended without a marker. Its bytes stay valid until the next Read.
		m, done = r.frame(), true
		r.buf, r.spare = r.spare, r.buf
	}
	if r.n == 0 {
		r.buf, r.seq, r.ts = r.buf[:0], seq, ts
	}
	if len(r.buf)+len(p) > maxAACFrame {
		r.n, r.skip, r.skipTS = 0, !mark, ts
		return m, done
	}
	r.buf = append(r.buf, p...)
	r.n++
	if !mark {
		return m, done
	}
	if done {
		r.ready = true
		return m, true
	}
	return r.frame(), true
}
