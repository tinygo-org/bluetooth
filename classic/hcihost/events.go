// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"errors"
	"time"

	"tinygo.org/x/bluetooth/hci"
)

type waiter struct {
	match func(code byte, p []byte) bool
	ch    chan []byte
}

func (h *Host) watch(n int, match func(code byte, p []byte) bool) *waiter {
	w := &waiter{match: match, ch: make(chan []byte, n)}
	h.mu.Lock()
	h.waiters = append(h.waiters, w)
	h.mu.Unlock()
	return w
}

func (h *Host) unwatch(w *waiter) {
	h.mu.Lock()
	for i, x := range h.waiters {
		if x == w {
			h.waiters = append(h.waiters[:i], h.waiters[i+1:]...)
			break
		}
	}
	h.mu.Unlock()
}

var errTimeout = errors.New("hcihost: no answer from the controller")

func (h *Host) next(w *waiter, d time.Duration) ([]byte, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case p := <-w.ch:
		return p, nil
	case <-t.C:
		return nil, errTimeout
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

	h.mu.Lock()
	var ws []*waiter
	for _, w := range h.waiters {
		if w.match(code, p) {
			ws = append(ws, w)
		}
	}
	h.mu.Unlock()
	if len(ws) == 0 {
		return true, nil
	}
	cp := make([]byte, 1+len(p))
	cp[0] = code
	copy(cp[1:], p)
	for _, w := range ws {
		select {
		case w.ch <- cp:
		default:
		}
	}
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
	if c.rxWant > 0 && len(c.rx) >= c.rxWant {
		c.Data(c.rx[:c.rxWant])
		c.rxWant = 0
		c.rx = c.rx[:0]
	}
	return nil
}
