// SPDX-License-Identifier: BSD-3-Clause

// Package sim simulates Bluetooth controllers on a shared air, each an
// hci.Transport, for testing without a radio. Links have a bit rate and
// the air can be jammed.
package sim

import (
	"crypto/rand"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/hci"
)

// Air is what the controllers share.
type Air struct {
	// Rate is each link's data rate in bytes per second (0: no limit).
	Rate int

	mu       sync.Mutex
	ctrls    []*Controller
	jamUntil time.Time
	nextH    uint16
}

// NewAir makes an air with a realistic rate.
func NewAir() *Air { return &Air{Rate: 150_000, nextH: 0x000B} }

// Jam stops everything on the air for d.
func (a *Air) Jam(d time.Duration) {
	a.mu.Lock()
	a.jamUntil = time.Now().Add(d)
	a.mu.Unlock()
}

func (a *Air) jammed() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Until(a.jamUntil)
}

// Controller is a simulated controller and an hci.Transport.
type Controller struct {
	air  *Air
	addr classic.Addr

	// ACLMax and ACLPackets are its outgoing buffers; set them before Init.
	ACLMax, ACLPackets int
	// Legacy makes it pair with a PIN instead of simple pairing.
	Legacy bool
	// RSSI is what Read RSSI returns for every link.
	RSSI int8

	toHost chan []byte
	rx     []byte // a packet from toHost, not yet taken by the host
	closed chan struct{}
	once   sync.Once

	mu          sync.Mutex
	name        string
	class       uint32
	scan        byte
	links       map[uint16]*link
	accept      map[classic.Addr]chan bool
	replies     chan []byte // pairing replies from the host, opcode first
	held        int         // ACL packets of ours not yet sent
	hostACLMax  int         // from Host Buffer Size, 0 if not set
	supervision uint16

	// Overrun counts ACL packets sent with no buffer free (a flow control bug).
	Overrun int
}

type link struct {
	handle    uint16
	peer      *Controller
	peerLink  *link
	addr      classic.Addr
	authed    atomic.Bool // set and read from the controllers' goroutines
	encrypted atomic.Bool
	tx        chan []byte
	gone      chan struct{}
}

// Controller adds a controller with address addr to the air.
func (a *Air) Controller(addr classic.Addr) *Controller {
	c := &Controller{
		air:        a,
		addr:       addr,
		ACLMax:     1021,
		ACLPackets: 8,
		toHost:     make(chan []byte, 512),
		closed:     make(chan struct{}),
		links:      map[uint16]*link{},
		accept:     map[classic.Addr]chan bool{},
		replies:    make(chan []byte, 16),
	}
	a.mu.Lock()
	a.ctrls = append(a.ctrls, c)
	a.mu.Unlock()
	return c
}

// Close takes the controller off the air.
func (c *Controller) Close() {
	c.once.Do(func() {
		c.mu.Lock()
		ls := make([]*link, 0, len(c.links))
		for _, l := range c.links {
			ls = append(ls, l)
		}
		c.mu.Unlock()
		for _, l := range ls {
			c.drop(l, 0x08, 0x08)
		}
		close(c.closed)
		a := c.air
		a.mu.Lock()
		for i, x := range a.ctrls {
			if x == c {
				a.ctrls = append(a.ctrls[:i], a.ctrls[i+1:]...)
				break
			}
		}
		a.mu.Unlock()
	})
}

var errClosed = errors.New("sim: controller closed")

// StartRead is part of hci.Transport. The simulator needs no flow control.
func (c *Controller) StartRead() {}

// EndRead is part of hci.Transport.
func (c *Controller) EndRead() {}

// Buffered returns the size of the next packet for the host, like the
// packet oriented transports do.
func (c *Controller) Buffered() int {
	if len(c.rx) == 0 {
		select {
		case p := <-c.toHost:
			c.rx = append(c.rx, p...)
		default:
		}
	}
	return len(c.rx)
}

// Read gives the host the bytes of the next packet.
func (c *Controller) Read(buf []byte) (int, error) {
	select {
	case <-c.closed:
		return 0, errClosed
	default:
	}
	n := copy(buf, c.rx)
	c.rx = c.rx[:copy(c.rx, c.rx[n:])]
	return n, nil
}

// Write takes one packet from the host.
func (c *Controller) Write(pkt []byte) (int, error) {
	if err := c.send(pkt); err != nil {
		return 0, err
	}
	return len(pkt), nil
}

func (c *Controller) send(pkt []byte) error {
	select {
	case <-c.closed:
		return errClosed
	default:
	}
	if len(pkt) < 1 {
		return nil
	}
	switch pkt[0] {
	case hci.PacketCommand:
		if len(pkt) >= 4 && int(pkt[3]) == len(pkt)-4 {
			c.command(uint16(pkt[1])|uint16(pkt[2])<<8, append([]byte(nil), pkt[4:]...))
		}
	case hci.PacketACLData:
		if len(pkt) >= 5 {
			c.aclOut(pkt[1:])
		}
	}
	return nil
}

func (c *Controller) event(code byte, p ...byte) {
	b := make([]byte, 3+len(p))
	b[0], b[1], b[2] = hci.PacketEvent, code, byte(len(p))
	copy(b[3:], p)
	select {
	case c.toHost <- b:
	case <-c.closed:
	}
}

func (c *Controller) complete(op uint16, ret ...byte) {
	c.event(hci.EventCmdComplete, append([]byte{1, byte(op), byte(op >> 8)}, ret...)...)
}

func (c *Controller) status(op uint16, st byte) {
	c.event(hci.EventCmdStatus, st, 1, byte(op), byte(op>>8))
}

func (c *Controller) find(a classic.Addr, scan byte) *Controller {
	c.air.mu.Lock()
	defer c.air.mu.Unlock()
	for _, x := range c.air.ctrls {
		x.mu.Lock()
		ok := x.addr == a && x.scan&scan != 0
		x.mu.Unlock()
		if ok {
			return x
		}
	}
	return nil
}

func (c *Controller) linkTo(a classic.Addr) *link {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range c.links {
		if l.addr == a {
			return l
		}
	}
	return nil
}

func (c *Controller) linkOf(p []byte) *link {
	if len(p) < 2 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.links[(uint16(p[0])|uint16(p[1])<<8)&0x0FFF]
}

func (c *Controller) command(op uint16, p []byte) {
	switch op {
	case opReset:
		c.mu.Lock()
		c.scan = 0
		c.held = 0
		c.hostACLMax = 0
		c.mu.Unlock()
		c.complete(op, 0)
	case opReadBDAddr:
		c.complete(op, append([]byte{0}, c.addr[:]...)...)
	case opReadBufferSize:
		c.complete(op, 0, byte(c.ACLMax), byte(c.ACLMax>>8), 64, byte(c.ACLPackets), byte(c.ACLPackets>>8), 8, 0)
	case opReadLocalVersion:
		c.complete(op, 0, 0x09, 0, 0, 0x09, 0x0F, 0, 0, 0)
	case opWriteLocalName:
		n := p
		for i, b := range n {
			if b == 0 {
				n = n[:i]
				break
			}
		}
		c.mu.Lock()
		c.name = string(n)
		c.mu.Unlock()
		c.complete(op, 0)
	case opWriteClassOfDevice:
		if len(p) >= 3 {
			c.mu.Lock()
			c.class = uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16
			c.mu.Unlock()
		}
		c.complete(op, 0)
	case opWriteScanEnable:
		if len(p) >= 1 {
			c.mu.Lock()
			c.scan = p[0]
			c.mu.Unlock()
		}
		c.complete(op, 0)
	case opSetEventMask, opWriteSimplePairingMode, opWriteInquiryMode,
		opWriteInquiryScanActivity, opWriteInquiryScanType,
		opWriteExtendedInquiry, opWriteDefaultLinkPolicy, opWritePageTimeout,
		opSetAFHClassification:
		c.complete(op, 0)
	case opWriteLinkPolicy, opReadRSSI:
		if len(p) < 2 {
			c.complete(op, 0x12)
			return
		}
		st := byte(0)
		if c.linkOf(p) == nil {
			st = 0x02
		}
		if op == opReadRSSI {
			c.complete(op, st, p[0], p[1], byte(c.RSSI))
			return
		}
		c.complete(op, st, p[0], p[1])
	case opSniffMode, opExitSniffMode:
		l := c.linkOf(p)
		if l == nil {
			c.status(op, 0x02)
			return
		}
		c.status(op, 0)
		// Mode Change goes to both hosts. See Core v5.4 Vol 4 Part E section 7.7.20.
		mode, interval := byte(0x00), []byte{0, 0}
		if op == opSniffMode && len(p) >= 4 {
			mode, interval = 0x02, p[2:4]
		}
		go func() {
			pl := l.peerLink
			l.peer.event(hci.EventModeChange, 0, byte(pl.handle), byte(pl.handle>>8), mode, interval[0], interval[1])
			c.event(hci.EventModeChange, 0, byte(l.handle), byte(l.handle>>8), mode, interval[0], interval[1])
		}()
	case opSwitchRole:
		var a classic.Addr
		copy(a[:], p)
		l := c.linkTo(a)
		if l == nil || len(p) < 7 {
			c.status(op, 0x02)
			return
		}
		c.status(op, 0)
		// Role Change goes to both hosts. See Core v5.4 Vol 4 Part E section 7.7.18.
		role := p[6] & 1
		go func() {
			l.peer.event(hci.EventRoleChange, append(append([]byte{0}, c.addr[:]...), 1-role)...)
			c.event(hci.EventRoleChange, append(append([]byte{0}, a[:]...), role)...)
		}()
	case opHostBufferSize:
		if len(p) >= 2 {
			c.mu.Lock()
			c.hostACLMax = int(p[0]) | int(p[1])<<8
			c.mu.Unlock()
		}
		c.complete(op, 0)
	case opWriteLinkSupervision:
		if len(p) >= 4 {
			c.mu.Lock()
			c.supervision = uint16(p[2]) | uint16(p[3])<<8
			c.mu.Unlock()
		}
		c.complete(op, 0, p[0], p[1])
	case opInquiry:
		c.status(op, 0)
		go c.inquiry()
	case opInquiryCancel:
		c.complete(op, 0)
	case opRemoteNameRequest:
		c.status(op, 0)
		go func() {
			time.Sleep(20 * time.Millisecond)
			var a classic.Addr
			copy(a[:], p)
			r := make([]byte, 255)
			copy(r[1:], a[:])
			if x := c.find(a, 0x02); x != nil {
				x.mu.Lock()
				copy(r[7:], x.name)
				x.mu.Unlock()
			} else {
				r[0] = 0x04
			}
			c.event(hci.EventRemoteNameComplete, r...)
		}()
	case opCreateConnection:
		var a classic.Addr
		copy(a[:], p)
		if c.linkTo(a) != nil {
			c.status(op, 0x0B)
			return
		}
		c.status(op, 0)
		go c.page(a)
	case opAcceptConnection, opRejectConnection:
		var a classic.Addr
		copy(a[:], p)
		c.mu.Lock()
		ch := c.accept[a]
		delete(c.accept, a)
		c.mu.Unlock()
		if ch == nil {
			c.status(op, 0x02)
			return
		}
		c.status(op, 0)
		ch <- op == opAcceptConnection
	case opDisconnect:
		l := c.linkOf(p)
		if l == nil {
			c.status(op, 0x02)
			return
		}
		c.status(op, 0)
		go c.drop(l, 0x16, p[2])
	case opAuthenticationRequest:
		l := c.linkOf(p)
		if l == nil {
			c.status(op, 0x02)
			return
		}
		c.status(op, 0)
		go c.authenticate(l)
	case opSetConnectionEncrypt:
		l := c.linkOf(p)
		if l == nil {
			c.status(op, 0x02)
			return
		}
		c.status(op, 0)
		go func() {
			time.Sleep(10 * time.Millisecond)
			st := byte(0)
			if !l.authed.Load() {
				st = 0x05
			}
			if st == 0 {
				l.encrypted.Store(true)
				l.peerLink.encrypted.Store(true)
				l.peer.event(hci.EventEncryptionChange, 0, byte(l.peerLink.handle), byte(l.peerLink.handle>>8), 1)
			}
			c.event(hci.EventEncryptionChange, st, byte(l.handle), byte(l.handle>>8), boolByte(st == 0))
		}()
	case opLinkKeyReply, opLinkKeyNegativeReply, opPINCodeReply,
		opIOCapabilityReply, opUserConfirmationReply,
		opIOCapabilityNegReply, opUserConfirmationNeg, opPINCodeNegativeReply:
		addr := make([]byte, 6)
		copy(addr, p)
		c.complete(op, append([]byte{0}, addr...)...)
		c.replies <- append([]byte{byte(op), byte(op >> 8)}, p...)
	default:
		c.complete(op, 0x01) // unknown command
	}
}

// Supervision is the last link supervision timeout set, in 0.625 ms slots.
func (c *Controller) Supervision() uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.supervision
}

func boolByte(b bool) byte {
	if b {
		return 1
	}
	return 0
}

func (c *Controller) inquiry() {
	time.Sleep(100 * time.Millisecond)
	c.air.mu.Lock()
	others := append([]*Controller(nil), c.air.ctrls...)
	c.air.mu.Unlock()
	for _, x := range others {
		x.mu.Lock()
		found := x != c && x.scan&0x01 != 0
		name, class := x.name, x.class
		x.mu.Unlock()
		if !found {
			continue
		}
		r := make([]byte, 255)
		r[0] = 1
		copy(r[1:], x.addr[:])
		r[7] = 0x01 // page scan R1
		r[9], r[10], r[11] = byte(class), byte(class>>8), byte(class>>16)
		r[14] = 0xC9 // -55 dBm
		e := r[15:]
		if len(name) > 238 {
			name = name[:238]
		}
		e[0] = byte(1 + len(name))
		e[1] = 0x09
		copy(e[2:], name)
		c.event(hci.EventExtendedInquiryResult, r...)
	}
	c.event(hci.EventInquiryComplete, 0)
}

func (a *Air) handle() uint16 {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := a.nextH
	a.nextH++
	return h
}

// page connects to the device at a, as Create Connection does.
func (c *Controller) page(a classic.Addr) {
	fail := func(st byte) {
		r := make([]byte, 11)
		r[0] = st
		copy(r[3:], a[:])
		r[9] = 1
		c.event(hci.EventConnComplete, r...)
	}
	time.Sleep(30 * time.Millisecond)
	x := c.find(a, 0x02)
	if x == nil {
		time.Sleep(200 * time.Millisecond)
		fail(0x04)
		return
	}
	ch := make(chan bool, 1)
	x.mu.Lock()
	x.accept[c.addr] = ch
	class := c.class
	x.mu.Unlock()
	req := make([]byte, 10)
	copy(req, c.addr[:])
	req[6], req[7], req[8] = byte(class), byte(class>>8), byte(class>>16)
	req[9] = 1
	x.event(hci.EventConnRequest, req...)
	var ok bool
	select {
	case ok = <-ch:
	case <-time.After(5 * time.Second):
		x.mu.Lock()
		delete(x.accept, c.addr)
		x.mu.Unlock()
		fail(0x10) // connection accept timeout
		return
	}
	if !ok {
		fail(0x0F) // rejected
		return
	}
	mine := &link{handle: c.air.handle(), peer: x, addr: a, tx: make(chan []byte, 64), gone: make(chan struct{})}
	theirs := &link{handle: c.air.handle(), peer: c, addr: c.addr, tx: make(chan []byte, 64), gone: make(chan struct{})}
	mine.peerLink, theirs.peerLink = theirs, mine
	// One link per pair: the second of two crossing pages fails, as on a
	// real controller ("connection already exists").
	c.air.mu.Lock()
	if c.linkTo(a) != nil || x.linkTo(c.addr) != nil {
		c.air.mu.Unlock()
		fail(0x0B)
		return
	}
	c.mu.Lock()
	c.links[mine.handle] = mine
	c.mu.Unlock()
	x.mu.Lock()
	x.links[theirs.handle] = theirs
	x.mu.Unlock()
	c.air.mu.Unlock()
	go c.radio(mine)
	go x.radio(theirs)
	done := func(ctrl *Controller, l *link) {
		r := make([]byte, 11)
		r[1], r[2] = byte(l.handle), byte(l.handle>>8)
		copy(r[3:], l.addr[:])
		r[9] = 1
		ctrl.event(hci.EventConnComplete, r...)
	}
	done(x, theirs)
	done(c, mine)
}

// drop ends a link, telling both hosts.
func (c *Controller) drop(l *link, ours, theirs byte) {
	c.mu.Lock()
	_, ok := c.links[l.handle]
	delete(c.links, l.handle)
	c.mu.Unlock()
	if !ok {
		return
	}
	close(l.gone)
	x, pl := l.peer, l.peerLink
	x.mu.Lock()
	_, pok := x.links[pl.handle]
	delete(x.links, pl.handle)
	x.mu.Unlock()
	if pok {
		close(pl.gone)
		x.event(hci.EventDisconnComplete, 0, byte(pl.handle), byte(pl.handle>>8), theirs)
	}
	c.event(hci.EventDisconnComplete, 0, byte(l.handle), byte(l.handle>>8), ours)
}

// reply waits for the host's answer to a pairing question.
func (c *Controller) reply(ops ...uint16) ([]byte, bool) {
	for {
		select {
		case r := <-c.replies:
			op := uint16(r[0]) | uint16(r[1])<<8
			for _, o := range ops {
				if o == op {
					return r, true
				}
			}
		case <-time.After(5 * time.Second):
			return nil, false
		case <-c.closed:
			return nil, false
		}
	}
}

// authenticate is Authentication Requested: use the keys, or pair.
func (c *Controller) authenticate(l *link) {
	x, pl := l.peer, l.peerLink
	finish := func(st byte) {
		if st == 0 {
			l.authed.Store(true)
			pl.authed.Store(true)
		}
		c.event(hci.EventAuthComplete, st, byte(l.handle), byte(l.handle>>8))
	}
	c.event(hci.EventLinkKeyRequest, l.addr[:]...)
	r, ok := c.reply(opLinkKeyReply, opLinkKeyNegativeReply)
	if !ok {
		finish(0x08)
		return
	}
	if uint16(r[0])|uint16(r[1])<<8 == opLinkKeyReply {
		key := r[8:24]
		x.event(hci.EventLinkKeyRequest, pl.addr[:]...)
		pr, ok := x.reply(opLinkKeyReply, opLinkKeyNegativeReply)
		if !ok || uint16(pr[0])|uint16(pr[1])<<8 != opLinkKeyReply || string(pr[8:24]) != string(key) {
			finish(0x06) // the other side has no key, or another one
			return
		}
		finish(0)
		return
	}

	if c.Legacy || x.Legacy {
		// Legacy pairing: both hosts give a PIN.
		c.event(hci.EventPINCodeRequest, l.addr[:]...)
		r, ok := c.reply(opPINCodeReply, opPINCodeNegativeReply)
		if !ok || uint16(r[0])|uint16(r[1])<<8 != opPINCodeReply {
			finish(0x18)
			return
		}
		x.event(hci.EventPINCodeRequest, pl.addr[:]...)
		pr, ok := x.reply(opPINCodeReply, opPINCodeNegativeReply)
		if !ok || uint16(pr[0])|uint16(pr[1])<<8 != opPINCodeReply {
			finish(0x18)
			return
		}
		// opcode (2), address (6), length (1), PIN (16)
		if r[8] != pr[8] || string(r[9:9+r[8]]) != string(pr[9:9+pr[8]]) {
			finish(0x05) // authentication failure: another PIN
			return
		}
		key := make([]byte, 16)
		_, _ = rand.Read(key)
		c.event(hci.EventLinkKeyNotification, append(append(append([]byte(nil), l.addr[:]...), key...), 0x00)...)
		x.event(hci.EventLinkKeyNotification, append(append(append([]byte(nil), pl.addr[:]...), key...), 0x00)...)
		finish(0)
		return
	}

	// Simple pairing, numeric comparison.
	c.event(hci.EventIOCapabilityRequest, l.addr[:]...)
	if r, ok = c.reply(opIOCapabilityReply, opIOCapabilityNegReply); !ok || uint16(r[0])|uint16(r[1])<<8 != opIOCapabilityReply {
		finish(0x18) // pairing not allowed
		return
	}
	x.event(hci.EventIOCapabilityResponse, append(append([]byte(nil), pl.addr[:]...), r[8:11]...)...)
	x.event(hci.EventIOCapabilityRequest, pl.addr[:]...)
	pr, ok := x.reply(opIOCapabilityReply, opIOCapabilityNegReply)
	if !ok || uint16(pr[0])|uint16(pr[1])<<8 != opIOCapabilityReply {
		finish(0x18) // the other side doesn't let us pair
		return
	}
	c.event(hci.EventIOCapabilityResponse, append(append([]byte(nil), l.addr[:]...), pr[8:11]...)...)
	num := []byte{0x40, 0xE2, 0x01, 0x00} // 123456
	c.event(hci.EventUserConfirmationRequest, append(append([]byte(nil), l.addr[:]...), num...)...)
	x.event(hci.EventUserConfirmationRequest, append(append([]byte(nil), pl.addr[:]...), num...)...)
	if r, ok = c.reply(opUserConfirmationReply, opUserConfirmationNeg); !ok || uint16(r[0])|uint16(r[1])<<8 != opUserConfirmationReply {
		finish(0x05)
		return
	}
	if pr, ok = x.reply(opUserConfirmationReply, opUserConfirmationNeg); !ok || uint16(pr[0])|uint16(pr[1])<<8 != opUserConfirmationReply {
		finish(0x05)
		return
	}
	c.event(hci.EventSimplePairingComplete, append([]byte{0}, l.addr[:]...)...)
	x.event(hci.EventSimplePairingComplete, append([]byte{0}, pl.addr[:]...)...)
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	c.event(hci.EventLinkKeyNotification, append(append(append([]byte(nil), l.addr[:]...), key...), 0x04)...)
	x.event(hci.EventLinkKeyNotification, append(append(append([]byte(nil), pl.addr[:]...), key...), 0x04)...)
	finish(0)
}

// aclOut takes an ACL packet from the host for the air.
func (c *Controller) aclOut(p []byte) {
	l := c.linkOf(p)
	if l == nil {
		return
	}
	c.mu.Lock()
	if c.held >= c.ACLPackets {
		c.Overrun++
	}
	c.held++
	c.mu.Unlock()
	select {
	case l.tx <- append([]byte(nil), p...):
	case <-l.gone:
	}
}

// radio sends a link's packets at the air's rate.
func (c *Controller) radio(l *link) {
	for {
		var p []byte
		select {
		case p = <-l.tx:
		case <-l.gone:
			c.mu.Lock()
			c.held = 0
			c.mu.Unlock()
			return
		}
		for d := c.air.jammed(); d > 0; d = c.air.jammed() {
			time.Sleep(d)
		}
		if r := c.air.Rate; r > 0 {
			time.Sleep(time.Duration(len(p)) * time.Second / time.Duration(r))
		}
		if !l.peer.deliver(l, p) {
			return
		}
		c.mu.Lock()
		if c.held > 0 {
			c.held--
		}
		c.mu.Unlock()
		c.event(hci.EventNumCompPkts, 1, byte(l.handle), byte(l.handle>>8), 1, 0)
	}
}

// deliver hands an ACL packet that came over the air to the host, in pieces
// no bigger than the host asked for with Host Buffer Size.
func (c *Controller) deliver(from *link, p []byte) bool {
	c.mu.Lock()
	limit := c.hostACLMax
	c.mu.Unlock()
	if len(p) < 4 || 4+(int(p[2])|int(p[3])<<8) > len(p) {
		return true
	}
	hf := uint16(p[0]) | uint16(p[1])<<8
	data := p[4 : 4+(int(p[2])|int(p[3])<<8)]
	if limit <= 0 {
		limit = len(data)
	}
	flags := hf & 0xF000
	for first := true; first || len(data) > 0; first = false {
		n := min(len(data), limit)
		b := make([]byte, 5+n)
		b[0] = hci.PacketACLData
		h := from.peerLink.handle | flags
		b[1], b[2] = byte(h), byte(h>>8)
		b[3], b[4] = byte(n), byte(n>>8)
		copy(b[5:], data[:n])
		data = data[n:]
		flags = 0x1000 // continuing
		select {
		case c.toHost <- b:
		case <-from.gone:
			return false
		}
	}
	return true
}
