// SPDX-License-Identifier: BSD-3-Clause

// Package avdtp implements AVDTP, the transport under A2DP, in both roles.
// Codecs: SBC, and AAC with frames made elsewhere. AVDTP is big-endian.
package avdtp

import (
	"errors"
	"strconv"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic/internal/wait"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sbc"
)

// Signal IDs.
const (
	sigDiscover    = 0x01
	sigGetCaps     = 0x02
	sigSetConfig   = 0x03
	sigGetConfig   = 0x04
	sigReconfigure = 0x05
	sigOpen        = 0x06
	sigStart       = 0x07
	sigClose       = 0x08
	sigSuspend     = 0x09
	sigAbort       = 0x0A
	sigSecurity    = 0x0B
	sigGetAllCaps  = 0x0C
	sigDelayReport = 0x0D
)

// Message types.
const (
	msgCommand       = 0
	msgGeneralReject = 1
	msgAccept        = 2
	msgReject        = 3
)

// Service categories.
const (
	catMediaTransport = 0x01
	catMediaCodec     = 0x07
	catDelayReporting = 0x08
)

// Error codes.
const (
	errBadLength      = 0x11
	errBadACPSEID     = 0x12
	errSEPInUse       = 0x13
	errBadServCat     = 0x17
	errUnsupportedCfg = 0x29
	errBadState       = 0x31
)

// mediaWait is how long a Start waits for a media channel that is opened but
// not yet handed to its stream.
const mediaWait = time.Second

// Media codec types.
const (
	CodecSBC = 0x00
	CodecAAC = 0x02
)

// Error is the other side's refusal, with AVDTP's error code.
type Error byte

func (e Error) Error() string {
	switch e {
	case errSEPInUse:
		return "avdtp: the speaker is busy with another stream"
	case errUnsupportedCfg:
		return "avdtp: the speaker doesn't take those settings"
	case errBadState:
		return "avdtp: not now, says the speaker"
	}
	return "avdtp: refused (error 0x" + strconv.FormatUint(uint64(e), 16) + ")"
}

var (
	errTimeout = errors.New("avdtp: no answer")
	// ErrClosed: the session or stream is gone.
	ErrClosed = errors.New("avdtp: closed")
	errBadMsg = errors.New("avdtp: malformed answer")
)

// Debug, when set, gets nonsensical answers in hex.
var Debug func(string)

func debugf(what string, signal byte, p []byte) {
	if Debug == nil {
		return
	}
	const hx = "0123456789abcdef"
	b := []byte("avdtp: " + what + " 0x")
	b = append(b, hx[signal>>4], hx[signal&15], ':', ' ')
	for _, c := range p {
		b = append(b, hx[c>>4], hx[c&15], ' ')
	}
	Debug(string(b))
}

// SBC is SBC's codec information: bit masks of choices, and the bitpool range.
type SBC struct {
	Freqs, Modes, Blocks, Subbands, Alloc byte
	MinBitpool, MaxBitpool                byte
}

// SBC bits.
const (
	Freq16000 = 0x80
	Freq32000 = 0x40
	Freq44100 = 0x20
	Freq48000 = 0x10

	ModeMono   = 0x08
	ModeDual   = 0x04
	ModeStereo = 0x02
	ModeJoint  = 0x01

	Blocks4  = 0x80
	Blocks8  = 0x40
	Blocks12 = 0x20
	Blocks16 = 0x10

	Subbands4 = 0x08
	Subbands8 = 0x04

	AllocSNR      = 0x02
	AllocLoudness = 0x01
)

// AllSBC is everything SBC offers, bitpool 2 to 53 (A2DP's top for 44.1 kHz stereo).
var AllSBC = SBC{0xF0, 0x0F, 0xF0, 0x0C, 0x03, 2, 53}

// Bytes encodes c (4 bytes).
func (c SBC) Bytes() []byte {
	return []byte{c.Freqs | c.Modes, c.Blocks | c.Subbands | c.Alloc, c.MinBitpool, c.MaxBitpool}
}

// ParseSBC decodes 4 bytes of SBC codec information.
func ParseSBC(b []byte) SBC {
	return SBC{b[0] & 0xF0, b[0] & 0x0F, b[1] & 0xF0, b[1] & 0x0C, b[1] & 0x03, b[2], b[3]}
}

// Choose picks a configuration for caps: 44.1 kHz, joint stereo, 16 blocks,
// 8 subbands, loudness, the highest bitpool up to maxBitpool.
func Choose(caps SBC, maxBitpool byte) (SBC, error) {
	pick := func(have byte, order ...byte) byte {
		for _, o := range order {
			if have&o != 0 {
				return o
			}
		}
		return 0
	}
	c := SBC{
		Freqs:    pick(caps.Freqs, Freq44100, Freq48000, Freq32000, Freq16000),
		Modes:    pick(caps.Modes, ModeJoint, ModeStereo, ModeDual, ModeMono),
		Blocks:   pick(caps.Blocks, Blocks16, Blocks12, Blocks8, Blocks4),
		Subbands: pick(caps.Subbands, Subbands8, Subbands4),
		Alloc:    pick(caps.Alloc, AllocLoudness, AllocSNR),
	}
	if c.Freqs == 0 || c.Modes == 0 || c.Blocks == 0 || c.Subbands == 0 || c.Alloc == 0 {
		return c, errors.New("avdtp: the speaker's SBC settings make no sense")
	}
	c.MinBitpool, c.MaxBitpool = caps.MinBitpool, caps.MaxBitpool
	if c.MinBitpool < 2 {
		c.MinBitpool = 2
	}
	if c.MaxBitpool > maxBitpool {
		c.MaxBitpool = maxBitpool
	}
	if c.MaxBitpool < c.MinBitpool {
		return c, errors.New("avdtp: no bitpool fits the speaker")
	}
	return c, nil
}

// SBC XQ bitpools: dual channel, 44.1 kHz; 47 ≈ 551 kbit/s, 38 ≈ 452 kbit/s.
const (
	XQBitpool    = 47
	XQMinBitpool = 38
)

// ChooseXQ picks SBC XQ if caps allow it, else Choose(maxBitpool).
func ChooseXQ(caps SBC, maxBitpool byte) (SBC, error) {
	c, err := Choose(caps, maxBitpool)
	if err != nil || caps.Modes&ModeDual == 0 || caps.MaxBitpool < XQMinBitpool {
		return c, err
	}
	c.Modes = ModeDual
	c.MaxBitpool = min(caps.MaxBitpool, XQBitpool)
	if c.MinBitpool > c.MaxBitpool {
		c.MinBitpool = c.MaxBitpool
	}
	return c, nil
}

// XQ reports whether c is SBC XQ.
func (c SBC) XQ() bool { return c.Modes == ModeDual && c.MaxBitpool >= XQMinBitpool }

// within reports whether caps allow c.
func (c SBC) within(caps SBC) bool {
	one := func(v, have byte) bool { return v != 0 && v&(v-1) == 0 && v&have == v }
	return one(c.Freqs, caps.Freqs) && one(c.Modes, caps.Modes) && one(c.Blocks, caps.Blocks) &&
		one(c.Subbands, caps.Subbands) && one(c.Alloc, caps.Alloc) &&
		c.MinBitpool >= caps.MinBitpool && c.MaxBitpool <= caps.MaxBitpool && c.MinBitpool <= c.MaxBitpool
}

// Codec is the encoder configuration for c at bitpool (clamped to c's range).
func (c SBC) Codec(bitpool int) sbc.Config {
	k := sbc.Config{SampleRate: 44100, Mode: sbc.JointStereo, Blocks: 16, Subbands: 8, Allocation: sbc.Loudness, Bitpool: bitpool}
	switch c.Freqs {
	case Freq16000:
		k.SampleRate = 16000
	case Freq32000:
		k.SampleRate = 32000
	case Freq48000:
		k.SampleRate = 48000
	}
	switch c.Modes {
	case ModeMono:
		k.Mode = sbc.Mono
	case ModeDual:
		k.Mode = sbc.DualChannel
	case ModeStereo:
		k.Mode = sbc.Stereo
	}
	switch c.Blocks {
	case Blocks4:
		k.Blocks = 4
	case Blocks8:
		k.Blocks = 8
	case Blocks12:
		k.Blocks = 12
	}
	if c.Subbands == Subbands4 {
		k.Subbands = 4
	}
	if c.Alloc == AllocSNR {
		k.Allocation = sbc.SNR
	}
	if k.Bitpool > int(c.MaxBitpool) {
		k.Bitpool = int(c.MaxBitpool)
	}
	if k.Bitpool < int(c.MinBitpool) {
		k.Bitpool = int(c.MinBitpool)
	}
	return k
}

// AAC is AAC's codec information (A2DP 4.5.2). Bitrate 0: not given.
type AAC struct {
	ObjectTypes byte
	Freqs       uint16 // 12 bits, 8000 at the top to 96000 at the bottom
	Channels    byte
	VBR         bool
	Bitrate     uint32 // 23 bits
}

// AAC bits.
const (
	AACMPEG2LC       = 0x80
	AACMPEG4LC       = 0x40
	AACMPEG4LTP      = 0x20
	AACMPEG4Scalable = 0x10

	AACFreq8000  = 0x800
	AACFreq11025 = 0x400
	AACFreq12000 = 0x200
	AACFreq16000 = 0x100
	AACFreq22050 = 0x080
	AACFreq24000 = 0x040
	AACFreq32000 = 0x020
	AACFreq44100 = 0x010
	AACFreq48000 = 0x008
	AACFreq64000 = 0x004
	AACFreq88200 = 0x002
	AACFreq96000 = 0x001

	AACMono   = 0x08
	AACStereo = 0x04
)

// AACBitrate is the highest AAC bitrate asked for, and the default.
const AACBitrate = 256000

// Bytes encodes c (6 bytes).
func (c AAC) Bytes() []byte {
	b := []byte{c.ObjectTypes, byte(c.Freqs >> 4), byte(c.Freqs<<4) | c.Channels&0x0F,
		byte(c.Bitrate>>16) & 0x7F, byte(c.Bitrate >> 8), byte(c.Bitrate)}
	if c.VBR {
		b[3] |= 0x80
	}
	return b
}

// ParseAAC decodes 6 bytes of AAC codec information.
func ParseAAC(b []byte) AAC {
	return AAC{
		ObjectTypes: b[0],
		Freqs:       uint16(b[1])<<4 | uint16(b[2]>>4),
		Channels:    b[2] & 0x0F,
		VBR:         b[3]&0x80 != 0,
		Bitrate:     uint32(b[3]&0x7F)<<16 | uint32(b[4])<<8 | uint32(b[5]),
	}
}

// ChooseAAC picks AAC LC, 44.1 kHz stereo, constant bitrate up to maxBitrate.
func ChooseAAC(caps AAC, maxBitrate uint32) (AAC, error) {
	c := AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq44100, Channels: AACStereo, Bitrate: maxBitrate}
	if caps.ObjectTypes&AACMPEG2LC == 0 {
		c.ObjectTypes = AACMPEG4LC
	}
	if caps.ObjectTypes&c.ObjectTypes == 0 || caps.Freqs&AACFreq44100 == 0 || caps.Channels&AACStereo == 0 {
		return c, errors.New("avdtp: the speaker takes no AAC LC at 44.1 kHz stereo")
	}
	if caps.Bitrate != 0 && caps.Bitrate < c.Bitrate {
		c.Bitrate = caps.Bitrate
	}
	return c, nil
}

// within reports whether caps allow c.
func (c AAC) within(caps AAC) bool {
	one := func(v, have uint16) bool { return v != 0 && v&(v-1) == 0 && v&have == v }
	return one(uint16(c.ObjectTypes), uint16(caps.ObjectTypes)) && one(c.Freqs, caps.Freqs) &&
		one(uint16(c.Channels), uint16(caps.Channels)) && (!c.VBR || caps.VBR) &&
		(caps.Bitrate == 0 || c.Bitrate <= caps.Bitrate)
}

// SampleRate is c's sampling frequency (0 for none).
func (c AAC) SampleRate() int {
	rates := [12]int{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000}
	for i, r := range rates {
		if c.Freqs == 1<<i {
			return r
		}
	}
	return 0
}

// within reports whether caps allow c.
func (c Caps) within(caps Caps) bool {
	if c.Codec != caps.Codec {
		return false
	}
	if c.Codec == CodecAAC {
		return c.AAC != nil && caps.AAC != nil && c.AAC.within(*caps.AAC)
	}
	return c.SBC.within(caps.SBC)
}

// Caps is what a stream end point can do.
type Caps struct {
	Codec          byte // CodecSBC or CodecAAC
	SBC            SBC
	AAC            *AAC // nil unless Codec is CodecAAC
	DelayReporting bool
}

func (c Caps) bytes(all bool) []byte {
	var b []byte
	if c.Codec == CodecAAC && c.AAC != nil {
		b = []byte{catMediaTransport, 0, catMediaCodec, 8, 0x00 << 4, CodecAAC}
		b = append(b, c.AAC.Bytes()...)
	} else {
		b = []byte{catMediaTransport, 0, catMediaCodec, 6, 0x00 << 4, CodecSBC}
		b = append(b, c.SBC.Bytes()...)
	}
	if all && c.DelayReporting {
		b = append(b, catDelayReporting, 0)
	}
	return b
}

// parseCaps reads service capabilities; ok is false unless SBC or AAC.
func parseCaps(b []byte) (c Caps, ok bool, bad byte) {
	for len(b) >= 2 {
		cat, n := b[0], int(b[1])
		if n > len(b)-2 {
			return c, false, errBadLength
		}
		v := b[2 : 2+n]
		switch cat {
		case catMediaCodec:
			switch {
			case n >= 6 && v[0]>>4 == 0 && v[1] == CodecSBC:
				c.Codec, c.SBC = CodecSBC, ParseSBC(v[2:])
				ok = true
			case n >= 8 && v[0]>>4 == 0 && v[1] == CodecAAC:
				a := ParseAAC(v[2:])
				c.Codec, c.AAC = CodecAAC, &a
				ok = true
			}
		case catDelayReporting:
			c.DelayReporting = true
		case catMediaTransport:
		default:
			if cat == 0 || cat > catDelayReporting {
				return c, false, errBadServCat
			}
		}
		b = b[2+n:]
	}
	return c, ok, 0
}

// Endpoint is one of our stream end points.
type Endpoint struct {
	SEID byte
	Sink bool
	Caps Caps

	// OnStart, when set, is called in its own goroutine. OnStop, when set, is
	// called on a goroutine shared with other short callbacks: it must return soon.
	OnStart func(*Stream)
	OnStop  func(*Stream)

	mu    sync.Mutex
	inUse bool
	off   bool // not offered (SetOffered)
}

// SetOffered sets whether the endpoint is listed and configurable.
func (e *Endpoint) SetOffered(on bool) {
	e.mu.Lock()
	e.off = !on
	e.mu.Unlock()
}

// Remote is a stream end point of the other side.
type Remote struct {
	SEID  byte
	InUse bool
	Sink  bool
	Audio bool
}

// Agent is AVDTP on one host.
type Agent struct {
	// OnSession is called, in its own goroutine, for each incoming session.
	OnSession func(*Session)

	// Old answers as a pre-1.3 device that rejects Get All Capabilities (for tests).
	Old bool

	m        *l2cap.Mux
	local    []*Endpoint
	mu       sync.Mutex
	sessions map[*l2cap.Link]*Session
}

// New puts AVDTP on the mux with our end points.
func New(m *l2cap.Mux, local ...*Endpoint) *Agent {
	a := &Agent{m: m, local: local, sessions: map[*l2cap.Link]*Session{}}
	m.Listen(l2cap.PSMAVDTP, a.accept)
	return a
}

// accept takes an incoming signaling or media channel.
func (a *Agent) accept(ch *l2cap.Channel) {
	a.mu.Lock()
	s := a.sessions[ch.Link()]
	if s == nil {
		s = a.newSession(ch)
		a.mu.Unlock()
		if a.OnSession != nil {
			go a.OnSession(s)
		}
		s.run()
		return
	}
	a.mu.Unlock()
	if !s.mediaArrived(ch) {
		ch.Close()
	}
}

func (a *Agent) newSession(ch *l2cap.Channel) *Session {
	s := &Session{a: a, sig: ch, done: make(chan struct{})}
	a.sessions[ch.Link()] = s
	return s
}

// SessionOn is the session on l, or nil.
func (a *Agent) SessionOn(l *l2cap.Link) *Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[l]
}

// Connect opens a session on l.
func (a *Agent) Connect(l *l2cap.Link) (*Session, error) {
	a.mu.Lock()
	if s := a.sessions[l]; s != nil {
		a.mu.Unlock()
		return s, nil
	}
	a.mu.Unlock()
	ch, err := l.Open(l2cap.PSMAVDTP)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if s := a.sessions[l]; s != nil {
		// The other side opened one at the same time: use it.
		a.mu.Unlock()
		ch.Close()
		return s, nil
	}
	s := a.newSession(ch)
	a.mu.Unlock()
	go s.run()
	return s, nil
}

// Session is the signaling with one device.
type Session struct {
	a   *Agent
	sig *l2cap.Channel

	mu     sync.Mutex
	label  byte
	calls  wait.Calls
	stream *Stream
	done   chan struct{}
	txMu   sync.Mutex
	tx     [64]byte
}

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Link is the session's link.
func (s *Session) Link() *l2cap.Link { return s.sig.Link() }

// Stream is the session's stream, if any, ours or set up by the other side.
func (s *Session) Stream() *Stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stream
}

// Close ends the session and its stream.
func (s *Session) Close() error { return s.sig.Close() }

func (s *Session) run() {
	defer s.end()
	for {
		p, err := s.sig.Read(0)
		if err != nil {
			return
		}
		if len(p) < 2 {
			continue
		}
		label, pkt, typ := p[0]>>4, p[0]>>2&3, p[0]&3
		if pkt != 0 {
			// Fragmented signaling: not needed at these sizes.
			if typ == msgCommand && pkt == 1 && len(p) >= 3 {
				s.reply(label, msgGeneralReject, p[2], nil)
			}
			continue
		}
		if typ == msgCommand {
			s.command(label, p[1]&0x3F, p[2:])
			continue
		}
		s.mu.Lock()
		c := s.calls.Take(label)
		s.mu.Unlock()
		if c != nil {
			c.B = append(c.B[:0], p...)
			c.C <- c.B
		}
	}
}

func (s *Session) end() {
	s.a.mu.Lock()
	if s.a.sessions[s.sig.Link()] == s {
		delete(s.a.sessions, s.sig.Link())
	}
	s.a.mu.Unlock()
	s.mu.Lock()
	st := s.stream
	s.stream = nil
	s.mu.Unlock()
	if st != nil {
		st.teardown()
	}
	close(s.done)
}

func (s *Session) send(b []byte) error {
	return s.sig.Send(b)
}

func (s *Session) reply(label, typ, signal byte, params []byte) {
	s.txMu.Lock()
	defer s.txMu.Unlock()
	b := append(s.tx[:0], label<<4|typ, signal)
	b = append(b, params...)
	_ = s.send(b)
}

// answer appends the parameters of an accept to dst, or returns the refusal.
func answer(dst []byte, signal byte, p []byte) ([]byte, error) {
	if len(p) < 2 || p[1]&0x3F != signal {
		debugf("answer to signal", signal, p)
		return nil, errBadMsg
	}
	switch p[0] & 3 {
	case msgAccept:
		return append(dst, p[2:]...), nil
	case msgGeneralReject:
		return nil, Error(0x19) // not supported command
	}
	r := p[2:]
	// Set Configuration's reject names the category first, Start/Suspend's the end point.
	if (signal == sigSetConfig || signal == sigReconfigure || signal == sigStart || signal == sigSuspend) && len(r) >= 2 {
		return nil, Error(r[1])
	}
	if len(r) >= 1 {
		return nil, Error(r[0])
	}
	debugf("refusal of signal", signal, p)
	return nil, errBadMsg
}

// request sends a command and appends its answer's parameters to dst.
func (s *Session) request(dst []byte, signal byte, params ...byte) ([]byte, error) {
	s.mu.Lock()
	label := s.label
	s.label = (s.label + 1) & 0x0F
	c := s.calls.Add(label)
	s.mu.Unlock()
	s.txMu.Lock()
	b := append(s.tx[:0], label<<4|msgCommand, signal)
	b = append(b, params...)
	err := s.send(b)
	s.txMu.Unlock()
	if err != nil {
		s.drop(label, c)
		return nil, err
	}
	// Stop the timer before the call goes back to the free list, where another request may take it.
	select {
	case p := <-c.C:
		c.T.Stop()
		dst, err = answer(dst, signal, p)
		// p is the call's buffer: done with it before another request takes the call.
		s.mu.Lock()
		s.calls.Put(c)
		s.mu.Unlock()
		return dst, err
	case <-c.T.Start(5 * time.Second):
		c.T.Stop()
		s.drop(label, c)
		return nil, errTimeout
	case <-s.done:
		c.T.Stop()
		return nil, ErrClosed
	}
}

// drop ends a request that got no answer. If run took it already, an answer
// may still come, so it is not used again.
func (s *Session) drop(label byte, c *wait.Call) {
	s.mu.Lock()
	if s.calls.At(label) == c {
		s.calls.Take(label)
		s.calls.Put(c)
	}
	s.mu.Unlock()
}

func (s *Session) endpoint(seid byte) *Endpoint {
	for _, e := range s.a.local {
		if e.SEID == seid {
			return e
		}
	}
	return nil
}

// acp finds the end point a command names, or rejects the command.
func (s *Session) acp(label, signal byte, p []byte) (*Endpoint, bool) {
	if len(p) < 1 {
		s.reply(label, msgReject, signal, []byte{errBadLength})
		return nil, false
	}
	e := s.endpoint(p[0] >> 2)
	if e == nil {
		s.reply(label, msgReject, signal, []byte{errBadACPSEID})
		return nil, false
	}
	return e, true
}

func (s *Session) streamOf(e *Endpoint) *Stream {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stream != nil && s.stream.local == e {
		return s.stream
	}
	return nil
}

// command handles a command from the other side.
func (s *Session) command(label, signal byte, p []byte) {
	switch signal {
	case sigDiscover:
		var r []byte
		for _, e := range s.a.local {
			e.mu.Lock()
			inUse, off := e.inUse, e.off
			e.mu.Unlock()
			if off {
				continue
			}
			b0 := e.SEID << 2
			if inUse {
				b0 |= 0x02
			}
			b1 := byte(0x00 << 4) // audio
			if e.Sink {
				b1 |= 0x08
			}
			r = append(r, b0, b1)
		}
		s.reply(label, msgAccept, signal, r)
	case sigGetCaps, sigGetAllCaps:
		if signal == sigGetAllCaps && s.a.Old {
			s.reply(label, msgReject, signal, nil) // as some old speakers do
			return
		}
		if e, ok := s.acp(label, signal, p); ok {
			s.reply(label, msgAccept, signal, e.Caps.bytes(signal == sigGetAllCaps))
		}
	case sigSetConfig:
		if len(p) < 2 {
			s.reply(label, msgReject, signal, []byte{0, errBadLength})
			return
		}
		e := s.endpoint(p[0] >> 2)
		if e == nil {
			s.reply(label, msgReject, signal, []byte{0, errBadACPSEID})
			return
		}
		caps, ok, bad := parseCaps(p[2:])
		if bad != 0 {
			s.reply(label, msgReject, signal, []byte{0, bad})
			return
		}
		if !ok || !caps.within(e.Caps) {
			s.reply(label, msgReject, signal, []byte{catMediaCodec, errUnsupportedCfg})
			return
		}
		e.mu.Lock()
		if e.off {
			e.mu.Unlock()
			s.reply(label, msgReject, signal, []byte{catMediaCodec, errUnsupportedCfg})
			return
		}
		busy := e.inUse
		e.inUse = !busy
		e.mu.Unlock()
		s.mu.Lock()
		if busy || s.stream != nil {
			s.mu.Unlock()
			if !busy {
				e.mu.Lock()
				e.inUse = false
				e.mu.Unlock()
			}
			s.reply(label, msgReject, signal, []byte{0, errSEPInUse})
			return
		}
		st := newStream(s, e, p[1]>>2, caps, caps.DelayReporting && e.Caps.DelayReporting)
		s.stream = st
		s.mu.Unlock()
		s.reply(label, msgAccept, signal, nil)
		if e.Sink && st.delayReporting {
			// Report our delay once configured, as A2DP asks.
			go st.reportDelay()
		}
	case sigGetConfig:
		if e, ok := s.acp(label, signal, p); ok {
			if st := s.streamOf(e); st != nil {
				s.reply(label, msgAccept, signal, st.caps().bytes(true))
			} else {
				s.reply(label, msgReject, signal, []byte{errBadState})
			}
		}
	case sigOpen:
		if e, ok := s.acp(label, signal, p); ok {
			st := s.streamOf(e)
			if st == nil || !st.setState(stateConfigured, stateOpening) {
				s.reply(label, msgReject, signal, []byte{errBadState})
				return
			}
			s.reply(label, msgAccept, signal, nil)
		}
	case sigStart, sigSuspend:
		if e, ok := s.acp(label, signal, p); ok {
			st := s.streamOf(e)
			from, to := stateOpen, stateStreaming
			if signal == sigSuspend {
				from, to = stateStreaming, stateOpen
			} else if st != nil && st.isState(stateOpening) {
				// The media channel can still be on its way to the stream.
				st.WaitOpen(mediaWait)
			}
			if st == nil || !st.setState(from, to) {
				s.reply(label, msgReject, signal, []byte{p[0], errBadState})
				return
			}
			s.reply(label, msgAccept, signal, nil)
			if signal == sigStart {
				st.started()
			} else {
				st.stopped()
			}
		}
	case sigClose, sigAbort:
		if e, ok := s.acp(label, signal, p); ok {
			st := s.streamOf(e)
			if st == nil {
				if signal == sigAbort {
					s.reply(label, msgAccept, signal, nil)
				} else {
					s.reply(label, msgReject, signal, []byte{errBadState})
				}
				return
			}
			s.reply(label, msgAccept, signal, nil)
			st.teardown()
		}
	case sigDelayReport:
		if e, ok := s.acp(label, signal, p); ok {
			if len(p) < 3 {
				s.reply(label, msgReject, signal, []byte{errBadLength})
				return
			}
			if st := s.streamOf(e); st != nil {
				st.mu.Lock()
				st.delay = time.Duration(uint16(p[1])<<8|uint16(p[2])) * 100 * time.Microsecond
				st.haveDelay = true
				st.mu.Unlock()
			}
			s.reply(label, msgAccept, signal, nil)
		}
	default:
		// Reconfigure, security control and newer: not supported.
		s.reply(label, msgGeneralReject, signal, nil)
	}
}

// Discover lists the other side's end points.
func (s *Session) Discover() ([]Remote, error) {
	p, err := s.request(nil, sigDiscover)
	if err != nil {
		return nil, err
	}
	var rs []Remote
	for ; len(p) >= 2; p = p[2:] {
		rs = append(rs, Remote{SEID: p[0] >> 2, InUse: p[0]&0x02 != 0, Audio: p[1]>>4 == 0, Sink: p[1]&0x08 != 0})
	}
	return rs, nil
}

// Capabilities asks what seid can do; ok is false without SBC or AAC.
func (s *Session) Capabilities(seid byte) (Caps, bool, error) {
	p, err := s.request(nil, sigGetAllCaps, seid<<2)
	if err != nil && err != ErrClosed && err != errTimeout {
		// Pre-1.3 devices reject this, some without a reason: ask the old way.
		p, err = s.request(nil, sigGetCaps, seid<<2)
	}
	if err != nil {
		return Caps{}, false, err
	}
	c, ok, _ := parseCaps(p)
	return c, ok, nil
}

// Configure sets up and opens an SBC stream from local to seid.
// Delay reports are used when both sides support them.
func (s *Session) Configure(local *Endpoint, seid byte, c SBC, remoteDelay bool) (*Stream, error) {
	return s.configure(local, seid, Caps{Codec: CodecSBC, SBC: c}, remoteDelay)
}

// ConfigureAAC is Configure for AAC.
func (s *Session) ConfigureAAC(local *Endpoint, seid byte, c AAC, remoteDelay bool) (*Stream, error) {
	return s.configure(local, seid, Caps{Codec: CodecAAC, AAC: &c}, remoteDelay)
}

var errWrongCodec = errors.New("avdtp: the end point is for another codec")

func (s *Session) configure(local *Endpoint, seid byte, c Caps, remoteDelay bool) (*Stream, error) {
	if local.Caps.Codec != c.Codec {
		return nil, errWrongCodec
	}
	local.mu.Lock()
	if local.inUse {
		local.mu.Unlock()
		return nil, Error(errSEPInUse)
	}
	local.inUse = true
	local.mu.Unlock()
	c.DelayReporting = remoteDelay && local.Caps.DelayReporting
	st := newStream(s, local, seid, c, c.DelayReporting)
	s.mu.Lock()
	if s.stream != nil {
		s.mu.Unlock()
		local.release()
		return nil, Error(errSEPInUse)
	}
	s.stream = st
	s.mu.Unlock()
	caps := []byte{seid << 2, local.SEID << 2}
	caps = append(caps, c.bytes(true)...)
	if _, err := s.request(nil, sigSetConfig, caps...); err != nil {
		st.forget()
		return nil, err
	}
	st.setState(stateConfigured, stateOpening)
	if _, err := s.request(nil, sigOpen, seid<<2); err != nil {
		st.teardown()
		return nil, err
	}
	ch, err := s.Link().Open(l2cap.PSMAVDTP)
	if err != nil {
		st.teardown()
		return nil, err
	}
	if !st.mediaOpen(ch) {
		ch.Close()
		return nil, ErrClosed
	}
	return st, nil
}

// mediaArrived takes the media channel of a stream the other side opened.
func (s *Session) mediaArrived(ch *l2cap.Channel) bool {
	s.mu.Lock()
	st := s.stream
	s.mu.Unlock()
	return st != nil && st.mediaOpen(ch)
}

func (e *Endpoint) release() {
	e.mu.Lock()
	e.inUse = false
	e.mu.Unlock()
}
