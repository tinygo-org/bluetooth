// SPDX-License-Identifier: BSD-3-Clause

// Package avrcp is AVRCP over AVCTP (PSM 0x17): pass-through buttons and
// absolute volume (AVRCP 1.4), as both controller and target.
package avrcp

import (
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic/internal/wait"
	"tinygo.org/x/bluetooth/classic/l2cap"
)

// PSM is AVCTP's control channel.
const PSM = 0x0017

const pidAVRCP = 0x110E

// Button is a pass-through operation.
type Button byte

const (
	VolumeUp   Button = 0x41
	VolumeDown Button = 0x42
	Mute       Button = 0x43
	Play       Button = 0x44
	Stop       Button = 0x45
	Pause      Button = 0x46
	Next       Button = 0x4B // "forward"
	Previous   Button = 0x4C // "backward"
)

func (b Button) String() string {
	switch b {
	case VolumeUp:
		return "volume up"
	case VolumeDown:
		return "volume down"
	case Mute:
		return "mute"
	case Play:
		return "play"
	case Stop:
		return "stop"
	case Pause:
		return "pause"
	case Next:
		return "next"
	case Previous:
		return "previous"
	}
	return "button"
}

// AV/C command and response types.
const (
	ctControl  = 0x0
	ctStatus   = 0x1
	ctNotify   = 0x3
	rsNotImpl  = 0x8
	rsAccepted = 0x9
	rsRejected = 0xA
	rsStable   = 0xC
	rsChanged  = 0xD
	rsInterim  = 0xF
)

// AV/C opcodes.
const (
	opVendor      = 0x00
	opUnitInfo    = 0x30
	opSubunitInfo = 0x31
	opPassThrough = 0x7C
)

const panel = 0x09<<3 | 0 // the subunit AVRCP talks to

// AVRCP PDUs (vendor dependent, Bluetooth SIG's company ID).
const (
	pduGetCapabilities = 0x10
	pduRegisterNotify  = 0x31
	pduSetAbsVolume    = 0x50
)

// Events.
const (
	EventVolumeChanged = 0x0D
)

// MaxVolume is the highest AVRCP volume (0-127).
const MaxVolume = 0x7F

var btSIG = [3]byte{0x00, 0x19, 0x58}

// Errors from a Session.
var (
	ErrNotImplemented = errors.New("avrcp: the device doesn't do that")
	ErrRejected       = errors.New("avrcp: the device refused")
	ErrClosed         = errors.New("avrcp: closed")
	errTimeout        = errors.New("avrcp: no answer")
	errBad            = errors.New("avrcp: malformed answer")
)

// Agent is AVRCP on one host.
type Agent struct {
	// OnButton is told of buttons pressed and released on the other device, each in its own goroutine.
	OnButton func(s *Session, b Button, pressed bool)
	// OnSetVolume, when set, gives us a volume the other device may set (0-127).
	// Calls come in order from one goroutine, and skip values that are already old.
	OnSetVolume func(v byte)
	// QuickSetVolume says OnSetVolume returns at once. It is then called on the
	// session's reader for every volume, and no goroutine is started. A source
	// sends a volume for each step of its slider, and each new goroutine takes
	// a stack, kilobytes on a microcontroller.
	QuickSetVolume bool
	// OnVolume is told when the other device's volume changes (after Session.WatchVolume).
	OnVolume func(s *Session, v byte)
	// OnSession is told of each session the other device opens.
	OnSession func(*Session)

	m        *l2cap.Mux
	mu       sync.Mutex
	sessions map[*l2cap.Link]*Session
	volume   byte

	setVol   byte // the latest volume for OnSetVolume
	setting  bool // the OnSetVolume goroutine runs
	setFresh bool // setVol has not gone to OnSetVolume
}

// New registers AVRCP on the mux. Call it before the host's Init.
func New(m *l2cap.Mux) *Agent {
	a := &Agent{m: m, sessions: map[*l2cap.Link]*Session{}, volume: 64}
	m.Listen(PSM, a.accept)
	return a
}

func (a *Agent) accept(ch *l2cap.Channel) {
	a.mu.Lock()
	if a.sessions[ch.Link()] != nil {
		a.mu.Unlock()
		ch.Close() // one control channel per link
		return
	}
	s := a.newSession(ch)
	a.mu.Unlock()
	if a.OnSession != nil {
		go a.OnSession(s)
	}
	s.run()
}

func (a *Agent) newSession(ch *l2cap.Channel) *Session {
	s := &Session{a: a, ch: ch, done: make(chan struct{}), watchLabel: -1, theirWatch: -1, lastVolume: -1}
	a.sessions[ch.Link()] = s
	return s
}

// Session is the session on l, or nil.
func (a *Agent) Session(l *l2cap.Link) *Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[l]
}

// Connect opens a session on l, or returns the existing one.
func (a *Agent) Connect(l *l2cap.Link) (*Session, error) {
	if s := a.Session(l); s != nil {
		return s, nil
	}
	ch, err := l.Open(PSM)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if s := a.sessions[l]; s != nil {
		a.mu.Unlock()
		ch.Close() // it opened one at the same moment
		return s, nil
	}
	s := a.newSession(ch)
	a.mu.Unlock()
	go s.run()
	return s, nil
}

// Volume is our volume (0-127).
func (a *Agent) Volume() byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.volume
}

// SetVolume changes our volume and notifies devices that registered for it.
func (a *Agent) SetVolume(v byte) {
	if v > MaxVolume {
		v = MaxVolume
	}
	a.mu.Lock()
	a.volume = v
	ss := make([]*Session, 0, len(a.sessions))
	for _, s := range a.sessions {
		ss = append(ss, s)
	}
	a.mu.Unlock()
	for _, s := range ss {
		s.volumeChanged(v)
	}
}

// Session is AVRCP with one device.
type Session struct {
	a  *Agent
	ch *l2cap.Channel

	mu         sync.Mutex
	label      byte
	calls      wait.Calls
	watchLabel int  // our volume registration with them (-1: none)
	lastVolume int  // their volume as last heard (-1: not yet)
	theirWatch int  // their volume registration with us (-1: none)
	setsVolume bool // they have set our volume
	done       chan struct{}
	txMu       sync.Mutex
	tx         [64]byte
}

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.done }

// Link is the session's link.
func (s *Session) Link() *l2cap.Link { return s.ch.Link() }

// Close ends the session.
func (s *Session) Close() error { return s.ch.Close() }

// SetsVolume reports whether the other device has set our volume with
// SetAbsoluteVolume. A source that does sends its audio at full scale and
// leaves the volume to us.
func (s *Session) SetsVolume() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setsVolume
}

func (s *Session) run() {
	defer func() {
		s.a.mu.Lock()
		if s.a.sessions[s.ch.Link()] == s {
			delete(s.a.sessions, s.ch.Link())
		}
		s.a.mu.Unlock()
		close(s.done)
	}()
	for {
		p, err := s.ch.Read(0)
		if err != nil {
			return
		}
		if len(p) < 3 || p[0]>>2&3 != 0 {
			continue // fragmented AVCTP: nothing here needs it
		}
		label, response := p[0]>>4, p[0]&0x02 != 0
		if uint16(p[1])<<8|uint16(p[2]) != pidAVRCP {
			if !response {
				s.send(label, true, true, nil) // invalid profile
			}
			continue
		}
		if len(p) < 6 {
			continue
		}
		if response {
			s.response(label, p[3:])
		} else {
			s.command(label, p[3]&0x0F, p[5], p[6:])
		}
	}
}

// send sends one AVCTP packet.
func (s *Session) send(label byte, response, ipid bool, frame []byte) error {
	s.txMu.Lock()
	defer s.txMu.Unlock()
	b0 := label << 4
	if response {
		b0 |= 0x02
	}
	if ipid {
		b0 |= 0x01
	}
	b := append(s.tx[:0], b0, pidAVRCP>>8, pidAVRCP&0xFF)
	b = append(b, frame...)
	return s.ch.Send(b)
}

// noPDU marks an AV/C frame that is not vendor dependent.
const noPDU = -1

// sendAVC sends an AV/C frame. For pdu >= 0 it is a vendor dependent frame for
// that AVRCP PDU, and the operands are its parameters.
func (s *Session) sendAVC(label byte, response bool, ctype, op byte, pdu int, operands ...byte) error {
	s.txMu.Lock()
	defer s.txMu.Unlock()
	b0 := label << 4
	if response {
		b0 |= 0x02
	}
	b := append(s.tx[:0], b0, pidAVRCP>>8, pidAVRCP&0xFF, ctype, panel, op)
	if pdu >= 0 {
		b = append(b, btSIG[0], btSIG[1], btSIG[2], byte(pdu), 0, byte(len(operands)>>8), byte(len(operands)))
	}
	b = append(b, operands...)
	return s.ch.Send(b)
}

// command answers a command from the other device.
func (s *Session) command(label, ctype, op byte, operands []byte) {
	switch op {
	case opUnitInfo:
		_ = s.sendAVC(label, true, rsStable, op, noPDU, 0x07, panel, 0xFF, 0xFF, 0xFF)
	case opSubunitInfo:
		_ = s.sendAVC(label, true, rsStable, op, noPDU, 0x07, panel, 0xFF, 0xFF, 0xFF)
	case opPassThrough:
		if len(operands) < 2 || s.a.OnButton == nil {
			_ = s.sendAVC(label, true, rsNotImpl, op, noPDU, operands...)
			return
		}
		_ = s.sendAVC(label, true, rsAccepted, op, noPDU, operands...)
		b, pressed := Button(operands[0]&0x7F), operands[0]&0x80 == 0
		go s.a.OnButton(s, b, pressed)
	case opVendor:
		s.vendorCommand(label, ctype, operands)
	default:
		_ = s.sendAVC(label, true, rsNotImpl, op, noPDU, operands...)
	}
}

func (s *Session) vendorCommand(label, ctype byte, ops []byte) {
	if len(ops) < 7 || ops[0] != btSIG[0] || ops[1] != btSIG[1] || ops[2] != btSIG[2] {
		_ = s.sendAVC(label, true, rsNotImpl, opVendor, noPDU, ops...)
		return
	}
	pdu := ops[3]
	n := int(ops[5])<<8 | int(ops[6])
	params := ops[7:]
	if n < len(params) {
		params = params[:n]
	}
	hasVolume := s.a.OnSetVolume != nil
	switch pdu {
	case pduGetCapabilities:
		if len(params) < 1 {
			_ = s.sendAVC(label, true, rsRejected, opVendor, int(pdu), 0x01) // invalid parameter
			return
		}
		switch params[0] {
		case 0x02: // company IDs
			_ = s.sendAVC(label, true, rsStable, opVendor, int(pdu), 0x02, 1, btSIG[0], btSIG[1], btSIG[2])
		case 0x03: // events
			if hasVolume {
				_ = s.sendAVC(label, true, rsStable, opVendor, int(pdu), 0x03, 1, EventVolumeChanged)
			} else {
				_ = s.sendAVC(label, true, rsStable, opVendor, int(pdu), 0x03, 0)
			}
		default:
			_ = s.sendAVC(label, true, rsRejected, opVendor, int(pdu), 0x01)
		}
	case pduRegisterNotify:
		if len(params) < 1 || params[0] != EventVolumeChanged || !hasVolume {
			_ = s.sendAVC(label, true, rsRejected, opVendor, int(pdu), 0x01)
			return
		}
		s.mu.Lock()
		s.theirWatch = int(label)
		s.mu.Unlock()
		_ = s.sendAVC(label, true, rsInterim, opVendor, int(pdu), EventVolumeChanged, s.a.Volume())
	case pduSetAbsVolume:
		if !hasVolume || len(params) < 1 {
			_ = s.sendAVC(label, true, rsNotImpl, opVendor, int(pdu))
			return
		}
		v := params[0] & MaxVolume
		s.mu.Lock()
		s.setsVolume = true
		s.mu.Unlock()
		if s.a.QuickSetVolume {
			s.a.mu.Lock()
			s.a.volume = v
			s.a.mu.Unlock()
			_ = s.sendAVC(label, true, rsAccepted, opVendor, int(pdu), v)
			s.a.OnSetVolume(v)
			return
		}
		s.a.mu.Lock()
		s.a.volume, s.a.setVol, s.a.setFresh = v, v, true
		start := !s.a.setting
		s.a.setting = true
		s.a.mu.Unlock()
		_ = s.sendAVC(label, true, rsAccepted, opVendor, int(pdu), v)
		if start {
			go s.a.setVolumes()
		}
	default:
		_ = s.sendAVC(label, true, rsRejected, opVendor, int(pdu), 0x00) // invalid command
	}
}

func (a *Agent) setVolumes() {
	for {
		a.mu.Lock()
		if !a.setFresh {
			a.setting = false
			a.mu.Unlock()
			return
		}
		v := a.setVol
		a.setFresh = false
		a.mu.Unlock()
		a.OnSetVolume(v)
	}
}

func (s *Session) volumeChanged(v byte) {
	s.mu.Lock()
	l := s.theirWatch
	s.theirWatch = -1 // it registers again for the next change
	s.mu.Unlock()
	if l >= 0 {
		_ = s.sendAVC(byte(l), true, rsChanged, opVendor, pduRegisterNotify, EventVolumeChanged, v)
	}
}

// response handles an answer to one of our commands.
func (s *Session) response(label byte, frame []byte) {
	s.mu.Lock()
	watch := s.watchLabel == int(label)
	c := s.calls.Take(label)
	s.mu.Unlock()
	if watch && frame[0]&0x0F == rsChanged {
		// Their volume changed: report it and register again.
		if p, ok := vendorParams(frame); ok && len(p) >= 2 && p[0] == EventVolumeChanged {
			s.mu.Lock()
			s.watchLabel = -1
			s.mu.Unlock()
			v := p[1] & MaxVolume
			s.mu.Lock()
			s.lastVolume = int(v)
			s.mu.Unlock()
			go func() {
				// One goroutine for both (stacks are costly): report, then register again,
				// whose interim answer catches any change in between.
				if f := s.a.OnVolume; f != nil {
					f(s, v)
				}
				now, err := s.WatchVolume()
				if err != nil {
					return
				}
				s.mu.Lock()
				changed := s.lastVolume != int(now)
				s.lastVolume = int(now)
				s.mu.Unlock()
				if f := s.a.OnVolume; changed && f != nil {
					f(s, now)
				}
			}()
		}
		return
	}
	if c != nil {
		c.B = append(c.B[:0], frame...)
		c.C <- c.B
	}
}

func vendorParams(f []byte) ([]byte, bool) {
	if len(f) < 10 || f[2] != opVendor {
		return nil, false
	}
	n := int(f[8])<<8 | int(f[9])
	p := f[10:]
	if n < len(p) {
		p = p[:n]
	}
	return p, true
}

// drop ends a request that got no answer. If response took it already, an
// answer may still come, so it is not used again.
func (s *Session) drop(label byte, c *wait.Call) {
	s.mu.Lock()
	if s.calls.At(label) == c {
		s.calls.Take(label)
		s.calls.Put(c)
	}
	s.mu.Unlock()
}

// request sends a command and waits for its answer; keep keeps the label for notifications.
// request sends a command. When dst is not nil, the answer frame is appended to it.
func (s *Session) request(dst []byte, keep bool, ctype, op byte, pdu int, operands ...byte) (byte, []byte, error) {
	s.mu.Lock()
	label := s.label
	for i := 0; i < 16 && (s.calls.At(label) != nil || s.watchLabel == int(label)); i++ {
		label = (label + 1) & 0x0F
	}
	s.label = (label + 1) & 0x0F
	c := s.calls.Add(label)
	if keep {
		s.watchLabel = int(label)
	}
	s.mu.Unlock()
	if err := s.sendAVC(label, false, ctype, op, pdu, operands...); err != nil {
		s.drop(label, c)
		return label, nil, err
	}
	// Stop the timer before the call goes back to the free list, where another request may take it.
	select {
	case f := <-c.C:
		c.T.Stop()
		rs := f[0] & 0x0F
		if dst != nil {
			dst = append(dst, f...)
		}
		// f is the call's buffer: done with it before another request takes the call.
		s.mu.Lock()
		s.calls.Put(c)
		s.mu.Unlock()
		switch rs {
		case rsNotImpl:
			return label, dst, ErrNotImplemented
		case rsRejected:
			return label, dst, ErrRejected
		}
		return label, dst, nil
	case <-c.T.Start(3 * time.Second):
		c.T.Stop()
		s.drop(label, c)
		return label, nil, errTimeout
	case <-s.done:
		c.T.Stop()
		return label, nil, ErrClosed
	}
}

// Press presses and releases a button on the other device.
func (s *Session) Press(b Button) error {
	for _, state := range []byte{0x00, 0x80} {
		if _, _, err := s.request(nil, false, ctControl, opPassThrough, noPDU, state|byte(b), 0); err != nil {
			return err
		}
	}
	return nil
}

// Events lists the events the other device supports.
func (s *Session) Events() ([]byte, error) {
	_, f, err := s.request(make([]byte, 0, 32), false, ctStatus, opVendor, pduGetCapabilities, 0x03)
	if err != nil {
		return nil, err
	}
	p, ok := vendorParams(f)
	if !ok || len(p) < 2 || p[0] != 0x03 || len(p) < 2+int(p[1]) {
		return nil, errBad
	}
	return p[2 : 2+int(p[1])], nil
}

// HasVolume reports whether the other device supports absolute volume.
func (s *Session) HasVolume() bool {
	ev, err := s.Events()
	if err != nil {
		return false
	}
	for _, e := range ev {
		if e == EventVolumeChanged {
			return true
		}
	}
	return false
}

// SetVolume sets the other device's volume (0-127) and returns the volume it took.
func (s *Session) SetVolume(v byte) (byte, error) {
	if v > MaxVolume {
		v = MaxVolume
	}
	var b [32]byte
	_, f, err := s.request(b[:0], false, ctControl, opVendor, pduSetAbsVolume, v)
	if err != nil {
		return 0, err
	}
	p, ok := vendorParams(f)
	if !ok || len(p) < 1 {
		return 0, errBad
	}
	return p[0] & MaxVolume, nil
}

// WatchVolume registers for volume changes (see Agent.OnVolume) and returns the volume now.
func (s *Session) WatchVolume() (byte, error) {
	var b [32]byte
	_, f, err := s.request(b[:0], true, ctNotify, opVendor, pduRegisterNotify, EventVolumeChanged, 0, 0, 0, 0)
	if err != nil {
		s.mu.Lock()
		s.watchLabel = -1
		s.mu.Unlock()
		return 0, err
	}
	p, ok := vendorParams(f)
	if !ok || len(p) < 2 || p[0] != EventVolumeChanged {
		return 0, errBad
	}
	return p[1] & MaxVolume, nil
}
