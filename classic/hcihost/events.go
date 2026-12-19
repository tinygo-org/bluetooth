// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"errors"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/internal/wait"
	"tinygo.org/x/bluetooth/hci"
)

// match picks events by code, and by an address or a connection handle at a
// fixed place in the parameters.
type match struct {
	codes  [4]byte
	n      int // codes in use
	min    int // the least parameter length
	addrAt int // the place of the address, or -1
	addr   classic.Addr
	handle int // the handle at p[1:], or -1
}

func matchCodes(codes ...byte) match {
	m := match{addrAt: -1, handle: -1}
	m.n = copy(m.codes[:], codes)
	return m
}

func matchAddr(code byte, at, min int, a classic.Addr) match {
	return match{codes: [4]byte{code}, n: 1, min: min, addrAt: at, addr: a, handle: -1}
}

func matchHandle(code byte, min int, handle uint16) match {
	return match{codes: [4]byte{code}, n: 1, min: min, addrAt: -1, handle: int(handle)}
}

func (m *match) ok(code byte, p []byte) bool {
	found := false
	for _, c := range m.codes[:m.n] {
		found = found || c == code
	}
	switch {
	case !found || len(p) < m.min:
		return false
	case m.addrAt >= 0:
		return len(p) >= m.addrAt+6 && addrOf(p[m.addrAt:m.addrAt+6]) == m.addr
	case m.handle >= 0:
		return len(p) >= 3 && int(le16(p[1:])&0x0FFF) == m.handle
	}
	return true
}

// waiter takes the events its match picks. A waiter for one event keeps it
// in buf, and goes back to the pool of the host after use.
type waiter struct {
	m     match
	ch    chan []byte
	timer wait.Timer
	got   bool
	buf   [256]byte
}

func (h *Host) watch(n int, m match) *waiter {
	h.mu.Lock()
	defer h.mu.Unlock()
	var w *waiter
	if k := len(h.spare); n == 1 && k > 0 {
		w = h.spare[k-1]
		h.spare = h.spare[:k-1]
	} else {
		w = &waiter{ch: make(chan []byte, n)}
	}
	w.m = m
	h.waiters = append(h.waiters, w)
	return w
}

// unwatch ends w. Events no longer reach it once unwatch returns.
func (h *Host) unwatch(w *waiter) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, x := range h.waiters {
		if x == w {
			h.waiters = append(h.waiters[:i], h.waiters[i+1:]...)
			break
		}
	}
	if cap(w.ch) == 1 {
		select {
		case <-w.ch:
		default:
		}
		w.got = false
		h.spare = append(h.spare, w)
	}
}

var errTimeout = errors.New("hcihost: no answer from the controller")

func (h *Host) next(w *waiter, d time.Duration) ([]byte, error) {
	defer w.timer.Stop()
	select {
	case p := <-w.ch:
		return p, nil
	case <-w.timer.Start(d):
		return nil, errTimeout
	}
}

// deliver hands an event to the waiters that match it. It holds h.mu, so
// that unwatch can put a waiter back in the pool. The sends do not block.
func (h *Host) deliver(code byte, p []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var cp []byte
	for _, w := range h.waiters {
		if !w.m.ok(code, p) {
			continue
		}
		if cap(w.ch) == 1 {
			if !w.got {
				w.got = true
				w.buf[0] = code
				w.ch <- w.buf[:1+copy(w.buf[1:], p)]
			}
			continue
		}
		if cp == nil {
			cp = make([]byte, 1+len(p))
			cp[0] = code
			copy(cp[1:], p)
		}
		select {
		case w.ch <- cp:
		default:
		}
	}
}

// handleEvent is the event handler of the hci package. It runs in the poll
// loop, so it sends replies without waiting for them.
func (h *Host) handleEvent(code byte, p []byte) (bool, error) {
	if f := h.OnLinkEvent; f != nil {
		switch code {
		case hci.EventConnRequest, hci.EventConnComplete, hci.EventDisconnComplete,
			hci.EventPINCodeRequest, hci.EventLinkKeyRequest, hci.EventLinkKeyNotification,
			hci.EventIOCapabilityRequest, hci.EventSimplePairingComplete:
			f(code, p)
		}
	}
	switch code {
	case hci.EventConnComplete:
		h.connComplete(p)
	case hci.EventConnRequest:
		h.connRequest(p)
	case hci.EventDisconnComplete:
		if len(p) >= 4 && p[0] == 0 {
			hd := le16(p[1:]) & 0x0FFF
			h.mu.Lock()
			c := h.conns[hd]
			delete(h.conns, hd)
			h.mu.Unlock()
			if c != nil {
				c.reason = p[3]
				close(c.closed)
			}
		}
	case hci.EventRoleChange:
		if len(p) >= 8 && h.OnRoleChange != nil {
			h.OnRoleChange(addrOf(p[1:7]), p[0], p[7] == 0)
		}
	case hci.EventModeChange:
		if len(p) >= 6 && h.OnModeChange != nil {
			h.OnModeChange(le16(p[1:])&0x0FFF, p[0], p[3], le16(p[4:]))
		}
	default:
		if len(p) >= 6 {
			h.pairingEvent(code, p)
		}
	}

	h.deliver(code, p)
	return true, nil
}

// connComplete handles a Connection Complete event. See Core v5.4 Vol 4 Part
// E section 7.7.3.
func (h *Host) connComplete(p []byte) {
	if len(p) < 11 || p[0] != 0 || p[9] != 1 { // ACL only
		return
	}
	c := &Conn{Handle: le16(p[1:]) & 0x0FFF, Addr: addrOf(p[3:9]), h: h, closed: make(chan struct{})}
	h.mu.Lock()
	cls, incoming := h.classes[c.Addr]
	c.Class = cls
	delete(h.classes, c.Addr)
	h.mu.Unlock()
	if incoming && !h.admit(c.Addr) {
		// Accepted before Admit refused it, so close it.
		h.reply(opDisconnect, []byte{byte(c.Handle), byte(c.Handle >> 8), 0x13})
		if f := h.OnTurnedAway; f != nil {
			f(c.Addr)
		}
		return
	}
	h.mu.Lock()
	h.conns[c.Handle] = c
	h.mu.Unlock()
	if h.OnConnect != nil {
		h.OnConnect(c)
	}
	if incoming && h.CentralIncoming == CentralSwitch {
		// Allow a role switch on this link, then ask for one.
		pol := h.LinkPolicy | 0x0001
		h.reply(opWriteLinkPolicy, []byte{byte(c.Handle), byte(c.Handle >> 8), byte(pol), byte(pol >> 8)})
		r := make([]byte, 7)
		copy(r, c.Addr[:]) // r[6] 0 asks to become the central
		h.reply(opSwitchRole, r)
	}
}

// connRequest handles a Connection Request event. See Core v5.4 Vol 4 Part E
// section 7.7.4.
func (h *Host) connRequest(p []byte) {
	if len(p) < 10 || p[9] != 1 { // ACL only
		return
	}
	a := addrOf(p[:6])
	if !h.admit(a) {
		r := make([]byte, 7)
		copy(r, a[:])
		r[6] = 0x0F // connection rejected due to unacceptable BD_ADDR
		h.reply(opRejectConnection, r)
		if f := h.OnTurnedAway; f != nil {
			f(a)
		}
		return
	}
	replace := h.Replace != nil && h.Replace(a)
	h.mu.Lock()
	h.classes[a] = uint32(p[6]) | uint32(p[7])<<8 | uint32(p[8])<<16
	var drop []uint16
	if replace {
		for hd, c := range h.conns {
			if c.Addr != a {
				drop = append(drop, hd)
			}
		}
	}
	h.mu.Unlock()
	for _, hd := range drop {
		h.reply(opDisconnect, []byte{byte(hd), byte(hd >> 8), 0x13})
	}
	r := make([]byte, 7)
	copy(r, p[:6])
	r[6] = 0x01 // stay peripheral
	if h.CentralIncoming == CentralAtAccept {
		r[6] = 0x00 // become the central
	}
	h.reply(opAcceptConnection, r)
}

// acl reassembles the L2CAP packets of a link. See Core v5.4 Vol 3 Part A
// section 7.2.
func (h *Host) acl(handle uint16, start bool, d []byte) error {
	h.mu.Lock()
	c := h.conns[handle]
	h.mu.Unlock()
	if c == nil || c.Data == nil {
		return nil
	}
	if start {
		c.rx = c.rx[:0]
		c.rxWant = -1
		if len(d) >= 4 {
			c.rxWant = 4 + int(le16(d))
		}
	} else if c.rxWant == 0 {
		return nil // lost the start
	}
	c.rx = append(c.rx, d...)
	if c.rxWant < 0 && len(c.rx) >= 4 {
		c.rxWant = 4 + int(le16(c.rx))
	}
	if c.MaxRx > 0 && (c.rxWant > c.MaxRx || len(c.rx) > c.MaxRx) {
		// Too big: drop it and its continuations. The length is up to the
		// other side, and the buffer keeps the size it grew to.
		c.rx = c.rx[:0]
		c.rxWant = 0
		return nil
	}
	if c.rxWant > 0 && len(c.rx) >= c.rxWant {
		c.Data(c.rx[:c.rxWant])
		c.rxWant = 0
		c.rx = c.rx[:0]
	}
	return nil
}
