// SPDX-License-Identifier: BSD-3-Clause

// Package l2cap implements L2CAP basic mode over the ACL links of hcihost.
package l2cap

import (
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/later"
	"tinygo.org/x/bluetooth/classic/internal/wait"
)

// Well-known PSMs.
const (
	PSMSDP   = 0x0001
	PSMAVDTP = 0x0019
)

const (
	cidSignal = 0x0001
	cidFirst  = 0x0040 // first dynamic CID; they go to 0xFFFF
	// defaultMTU applies when the other side gives none.
	defaultMTU = 672
	// minMTU is the smallest BR/EDR MTU (Core v5.4, Vol 3, Part A, 5.1).
	minMTU = 48
)

// Signaling codes.
const (
	sigReject     = 0x01
	sigConnReq    = 0x02
	sigConnRsp    = 0x03
	sigConfigReq  = 0x04
	sigConfigRsp  = 0x05
	sigDisconnReq = 0x06
	sigDisconnRsp = 0x07
	sigEchoReq    = 0x08
	sigEchoRsp    = 0x09
	sigInfoReq    = 0x0A
	sigInfoRsp    = 0x0B
)

func le16(b []byte) uint16       { return uint16(b[0]) | uint16(b[1])<<8 }
func putLE16(b []byte, v uint16) { b[0], b[1] = byte(v), byte(v>>8) }

// Mux is a host's L2CAP: every link's channels.
type Mux struct {
	// MTU is the largest packet our channels take.
	MTU int
	// Queue is how many unread packets a channel holds (default 32).
	Queue int

	// OnLink, when set, is called with each new link; it must not block.
	OnLink func(*Link)

	// RxSlots, when set before the first link, reuses that many receive buffers
	// per link, sparing a microcontroller's GC. A queued packet is then valid only
	// until RxSlots more arrive: keep Queue < RxSlots/2 and use each packet before the next Read.
	RxSlots int

	h      *hcihost.Host
	mu     sync.Mutex
	links  map[*hcihost.Conn]*Link
	listen map[uint16]func(*Channel)
	spare  []rxRing // receive buffers of closed links
}

// rxRing keeps its position, so a packet still queued from a closed link
// stays valid until RxSlots more arrive on the next link.
type rxRing struct {
	slots [][]byte
	slot  int
}

// New puts L2CAP on the host; call it before the host's Init.
func New(h *hcihost.Host) *Mux {
	m := &Mux{MTU: defaultMTU, Queue: 32, h: h, links: map[*hcihost.Conn]*Link{}, listen: map[uint16]func(*Channel){}}
	h.OnConnect = m.connected
	return m
}

// Listen calls accept, in its own goroutine, with each channel opened to psm.
func (m *Mux) Listen(psm uint16, accept func(*Channel)) {
	m.mu.Lock()
	m.listen[psm] = accept
	m.mu.Unlock()
}

// Link is the L2CAP side of ACL link c.
func (m *Mux) Link(c *hcihost.Conn) *Link {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.links[c]
}

func (m *Mux) connected(c *hcihost.Conn) {
	l := &Link{
		m:     m,
		c:     c,
		chans: map[uint16]*Channel{},
		next:  cidFirst,
		rx:    make(chan []byte, 64),
	}
	if m.RxSlots > 0 {
		l.rx = make(chan []byte, m.RxSlots/2)
		if reuseSlots {
			l.rxRing = m.takeRing()
		}
	}
	m.mu.Lock()
	m.links[c] = l
	m.mu.Unlock()
	c.Data = l.data
	go l.run()
	if m.OnLink != nil {
		m.OnLink(l)
	}
}

func (m *Mux) takeRing() rxRing {
	m.mu.Lock()
	defer m.mu.Unlock()
	for n := len(m.spare); n > 0; n-- {
		r := m.spare[n-1]
		m.spare = m.spare[:n-1]
		if len(r.slots) == m.RxSlots && cap(r.slots[0]) == 4+m.MTU {
			return r
		}
	}
	r := rxRing{slots: make([][]byte, m.RxSlots)}
	for i := range r.slots {
		r.slots[i] = make([]byte, 0, 4+m.MTU)
	}
	return r
}

// Link carries channels over one ACL link.
type Link struct {
	m *Mux
	c *hcihost.Conn

	mu    sync.Mutex
	chans map[uint16]*Channel // by our CID
	next  uint16
	ident byte

	rx      chan []byte
	Dropped int // packets lost because the link's queue was full

	// rxRing holds the receive buffers used in turn (Mux.RxSlots; nil: allocate).
	rxRing

	sigMu  sync.Mutex
	sigBuf [64]byte
}

// Conn is the ACL link.
func (l *Link) Conn() *hcihost.Conn { return l.c }

// data takes a packet from the host's reader. It must not block: the
// reader also delivers the flow control senders wait for.
func (l *Link) data(pdu []byte) {
	if l.slots != nil && len(l.rx) == cap(l.rx) {
		// Full: drop before taking a slot, which may still hold a queued packet.
		l.Dropped++
		return
	}
	var p []byte
	if l.slots == nil || len(pdu) > cap(l.slots[l.slot]) {
		p = append([]byte(nil), pdu...) // bigger than our MTU: rare
	} else {
		p = append(l.slots[l.slot][:0], pdu...)
		l.slot = (l.slot + 1) % len(l.slots)
	}
	select {
	case l.rx <- p:
	default:
		l.Dropped++
	}
}

func (l *Link) run() {
	for {
		select {
		case p := <-l.rx:
			l.packet(p)
		case <-l.c.Closed():
			// The host delivers no more data after the close, so the ring is free.
			l.m.mu.Lock()
			delete(l.m.links, l.c)
			if l.slots != nil {
				l.m.spare = append(l.m.spare, l.rxRing)
			}
			l.m.mu.Unlock()
			l.mu.Lock()
			chans := l.chans
			l.chans = map[uint16]*Channel{}
			l.mu.Unlock()
			for _, ch := range chans {
				ch.shut(l.c.Reason())
			}
			return
		}
	}
}

func (l *Link) packet(p []byte) {
	if len(p) < 4 {
		return
	}
	n, cid := int(le16(p)), le16(p[2:])
	if n > len(p)-4 {
		return
	}
	p = p[4 : 4+n]
	if cid == cidSignal {
		for len(p) >= 4 {
			k := int(le16(p[2:]))
			if k > len(p)-4 {
				return
			}
			l.signal(p[0], p[1], p[4:4+k])
			p = p[4+k:]
		}
		return
	}
	l.mu.Lock()
	ch := l.chans[cid]
	l.mu.Unlock()
	if ch != nil {
		ch.deliver(p)
	}
}

func (l *Link) send(code, ident byte, parts ...[]byte) error {
	l.sigMu.Lock()
	defer l.sigMu.Unlock()
	b := l.sigBuf[:8]
	for _, x := range parts {
		b = append(b, x...)
	}
	putLE16(b[0:], uint16(len(b)-4))
	putLE16(b[2:], cidSignal)
	b[4], b[5] = code, ident
	putLE16(b[6:], uint16(len(b)-8))
	return l.c.Send(b)
}

func (l *Link) newIdent() byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ident++
	if l.ident == 0 {
		l.ident = 1
	}
	return l.ident
}

func (l *Link) newChannel(psm uint16) *Channel {
	l.mu.Lock()
	defer l.mu.Unlock()
	for {
		if l.next < cidFirst {
			l.next = cidFirst // after a wrap (Core v5.4, Vol 3, Part A, 2.1)
		}
		if l.chans[l.next] == nil {
			break
		}
		l.next++
	}
	ch := &Channel{
		l:         l,
		PSM:       psm,
		local:     l.next,
		RemoteMTU: defaultMTU,
		opened:    make(chan struct{}),
		closed:    make(chan struct{}),
		in:        make(chan []byte, l.m.Queue),
	}
	l.next++
	l.chans[ch.local] = ch
	return ch
}

func (l *Link) byLocal(cid uint16) *Channel {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.chans[cid]
}

func (l *Link) byRemote(cid uint16) *Channel {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, ch := range l.chans {
		if ch.remote == cid {
			return ch
		}
	}
	return nil
}

func (l *Link) forget(ch *Channel) {
	l.mu.Lock()
	if l.chans[ch.local] == ch {
		delete(l.chans, ch.local)
	}
	l.mu.Unlock()
}

func u16(v uint16) []byte { return []byte{byte(v), byte(v >> 8)} }

func (l *Link) signal(code, ident byte, p []byte) {
	switch code {
	case sigConnReq:
		if len(p) < 4 {
			return
		}
		psm, scid := le16(p), le16(p[2:])
		l.m.mu.Lock()
		accept := l.m.listen[psm]
		l.m.mu.Unlock()
		if accept == nil {
			_ = l.send(sigConnRsp, ident, u16(0), u16(scid), u16(0x0002), u16(0)) // PSM not supported
			return
		}
		ch := l.newChannel(psm)
		ch.remote = scid
		ch.accept = accept
		_ = l.send(sigConnRsp, ident, u16(ch.local), u16(scid), u16(0), u16(0))
		ch.configure()
	case sigConnRsp:
		if len(p) < 8 {
			return
		}
		dcid, scid, result := le16(p), le16(p[2:]), le16(p[4:])
		ch := l.byLocal(scid)
		if ch == nil {
			return
		}
		switch result {
		case 0:
			ch.mu.Lock()
			ch.remote = dcid
			ch.mu.Unlock()
			ch.configure()
		case 1: // pending (the other side checks security): wait
		default:
			l.forget(ch)
			ch.shut(ConnError(result))
		}
	case sigConfigReq:
		if len(p) < 4 {
			return
		}
		ch := l.byLocal(le16(p))
		if ch == nil {
			_ = l.send(sigReject, ident, u16(0x0002), p[:2], u16(0)) // invalid CID
			return
		}
		mtu, unknown := defaultMTU, []byte(nil)
		for o := p[4:]; len(o) >= 2 && int(o[1]) <= len(o)-2; o = o[2+int(o[1]):] {
			switch t := o[0] &^ 0x80; {
			case t == 0x01 && o[1] == 2:
				mtu = int(le16(o[2:]))
			case t == 0x02 || t == 0x03: // flush timeout, quality of service: fine
			case o[0]&0x80 == 0:
				unknown = append(unknown, o[:2+int(o[1])]...)
			}
		}
		if unknown != nil {
			_ = l.send(sigConfigRsp, ident, u16(ch.remote), u16(0), u16(0x0003), unknown)
			return
		}
		if mtu < minMTU {
			_ = l.send(sigConfigRsp, ident, u16(ch.remote), u16(0), u16(0x0001), []byte{0x01, 2}, u16(minMTU)) // unacceptable parameters
			return
		}
		ch.mu.Lock()
		ch.RemoteMTU = mtu
		ch.mu.Unlock()
		_ = l.send(sigConfigRsp, ident, u16(ch.remote), u16(0), u16(0))
		ch.configured(false)
	case sigConfigRsp:
		if len(p) < 6 {
			return
		}
		ch := l.byLocal(le16(p))
		if ch == nil {
			return
		}
		if r := le16(p[4:]); r != 0 {
			l.forget(ch)
			ch.shut(errors.New("l2cap: the device refused the channel's settings"))
			_ = l.send(sigDisconnReq, l.newIdent(), u16(ch.remote), u16(ch.local))
			return
		}
		ch.configured(true)
	case sigDisconnReq:
		if len(p) < 4 {
			return
		}
		dcid, scid := le16(p), le16(p[2:])
		_ = l.send(sigDisconnRsp, ident, u16(dcid), u16(scid))
		if ch := l.byLocal(dcid); ch != nil {
			l.forget(ch)
			ch.shut(ErrClosed)
		}
	case sigDisconnRsp:
		if len(p) < 4 {
			return
		}
		if ch := l.byLocal(le16(p[2:])); ch != nil {
			l.forget(ch)
			ch.shut(ErrClosed)
		}
	case sigEchoReq:
		_ = l.send(sigEchoRsp, ident, p)
	case sigInfoReq:
		if len(p) < 2 {
			return
		}
		switch le16(p) {
		case 0x0002: // extended features: none
			_ = l.send(sigInfoRsp, ident, p[:2], u16(0), []byte{0, 0, 0, 0})
		default:
			_ = l.send(sigInfoRsp, ident, p[:2], u16(0x0001)) // not supported
		}
	case sigEchoRsp, sigInfoRsp, sigReject:
	default:
		_ = l.send(sigReject, ident, u16(0)) // not understood
	}
}

// ConnError is the other side's refusal of a channel.
type ConnError uint16

func (e ConnError) Error() string {
	switch e {
	case 0x0002:
		return "l2cap: the device doesn't offer that service"
	case 0x0003:
		return "l2cap: the device wants a secure link first"
	case 0x0004:
		return "l2cap: the device has no room for another channel"
	}
	return "l2cap: the device refused the channel"
}

// ErrClosed is returned on a closed channel.
var ErrClosed = errors.New("l2cap: channel closed")

var errTimeout = errors.New("l2cap: no answer from the device")

// Open opens a channel to psm.
func (l *Link) Open(psm uint16) (*Channel, error) {
	ch := l.newChannel(psm)
	if err := l.send(sigConnReq, l.newIdent(), u16(psm), u16(ch.local)); err != nil {
		l.forget(ch)
		return nil, err
	}
	t := time.NewTimer(30 * time.Second) // stopped, not left to run for 30 s
	defer t.Stop()
	select {
	case <-ch.opened:
		return ch, nil
	case <-ch.closed:
		return nil, ch.err
	case <-t.C:
		l.forget(ch)
		ch.shut(errTimeout)
		return nil, errTimeout
	}
}

// Channel is an L2CAP channel.
type Channel struct {
	PSM uint16
	// RemoteMTU is the largest packet the other side takes.
	RemoteMTU int

	l      *Link
	accept func(*Channel)

	mu            sync.Mutex
	local, remote uint16
	sentConfig    bool
	ours, theirs  bool // our settings accepted, theirs accepted
	opened        chan struct{}
	closed        chan struct{}
	err           error
	onClose       []func()

	in      chan []byte
	Dropped int // packets lost because nothing read them

	rdMu  sync.Mutex
	timer wait.Timer

	txMu sync.Mutex
	tx   []byte
}

// Link is the channel's link.
func (ch *Channel) Link() *Link { return ch.l }

// configure sends our settings (just the MTU).
func (ch *Channel) configure() {
	ch.mu.Lock()
	if ch.sentConfig {
		ch.mu.Unlock()
		return
	}
	ch.sentConfig = true
	remote := ch.remote
	ch.mu.Unlock()
	_ = ch.l.send(sigConfigReq, ch.l.newIdent(), u16(remote), u16(0), []byte{0x01, 2}, u16(uint16(ch.l.m.MTU)))
}

// configured marks one side's settings accepted; both open the channel.
func (ch *Channel) configured(ours bool) {
	ch.mu.Lock()
	if ours {
		ch.ours = true
	} else {
		ch.theirs = true
	}
	open := ch.ours && ch.theirs
	select {
	case <-ch.opened:
		open = false
	default:
	}
	if open {
		close(ch.opened)
	}
	ch.mu.Unlock()
	if open && ch.accept != nil {
		go ch.accept(ch)
	}
}

func (ch *Channel) shut(err error) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	select {
	case <-ch.closed:
	default:
		ch.err = err
		close(ch.closed)
		for _, f := range ch.onClose {
			later.Run(f)
		}
		ch.onClose = nil
	}
}

// Closed is closed once the channel closes.
func (ch *Channel) Closed() <-chan struct{} { return ch.closed }

// OnClose calls f on a shared goroutine once the channel closes (or now).
// Saves a waiting goroutine's stack, kilobytes on a microcontroller. f must return soon.
func (ch *Channel) OnClose(f func()) {
	ch.mu.Lock()
	defer ch.mu.Unlock()
	select {
	case <-ch.closed:
		later.Run(f)
	default:
		ch.onClose = append(ch.onClose, f)
	}
}

// deliver must not block: the link's signaling and close wait on it.
func (ch *Channel) deliver(p []byte) {
	select {
	case ch.in <- p:
	default:
		ch.Dropped++
	}
}

// Read waits up to d (0: forever) for the next packet.
func (ch *Channel) Read(d time.Duration) ([]byte, error) {
	select {
	case p := <-ch.in:
		return p, nil
	default:
	}
	ch.rdMu.Lock()
	defer ch.rdMu.Unlock()
	tc := ch.timer.Start(d)
	defer ch.timer.Stop()
	select {
	case p := <-ch.in:
		return p, nil
	case <-ch.closed:
		// Packets from before the close are still read.
		select {
		case p := <-ch.in:
			return p, nil
		default:
		}
		return nil, ch.err
	case <-tc:
		return nil, errTimeout
	}
}

// ErrTooBig is returned for a packet over the other side's MTU.
var ErrTooBig = errors.New("l2cap: packet bigger than the channel takes")

// smallTx is the initial send buffer; it grows to the MTU when needed.
const smallTx = 64

// Send sends one packet.
func (ch *Channel) Send(p []byte) error {
	if len(p) > ch.RemoteMTU {
		return ErrTooBig
	}
	select {
	case <-ch.closed:
		return ch.err
	default:
	}
	ch.txMu.Lock()
	defer ch.txMu.Unlock()
	if cap(ch.tx) < 4+len(p) {
		// Sized on first send, so signaling channels don't hold an MTU buffer each.
		n := smallTx
		if len(p) > smallTx {
			n = max(ch.l.m.MTU, len(p))
		}
		ch.tx = make([]byte, 4, 4+n)
	}
	b := append(ch.tx[:4], p...)
	ch.tx = b[:4]
	putLE16(b, uint16(len(p)))
	putLE16(b[2:], ch.remote)
	return ch.l.c.Send(b)
}

// Close closes the channel.
func (ch *Channel) Close() error {
	select {
	case <-ch.closed:
		return nil
	default:
	}
	if err := ch.l.send(sigDisconnReq, ch.l.newIdent(), u16(ch.remote), u16(ch.local)); err != nil {
		return err
	}
	select {
	case <-ch.closed:
	case <-time.After(5 * time.Second):
		ch.l.forget(ch)
		ch.shut(ErrClosed)
	}
	return nil
}
