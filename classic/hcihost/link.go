// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"errors"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/hci"
)

// Inquiry finds devices for about d, in 1.28 s steps, and asks the ones
// without a name for it.
func (h *Host) Inquiry(d time.Duration) ([]classic.Device, error) {
	w := h.watch(64, func(code byte, p []byte) bool {
		switch code {
		case hci.EventInquiryResult, hci.EventInquiryResultRSSI, hci.EventExtendedInquiryResult, hci.EventInquiryComplete:
			return true
		}
		return false
	})
	defer h.unwatch(w)
	units := int(d / (1280 * time.Millisecond))
	if units < 1 {
		units = 1
	} else if units > 0x30 {
		units = 0x30
	}
	// GIAC, length, unlimited responses. See Core v5.4 Vol 4 Part E section 7.1.1.
	if _, err := h.Command(opInquiry, []byte{0x33, 0x8B, 0x9E, byte(units), 0}); err != nil {
		return nil, err
	}
	var found []classic.Device
	add := func(dv classic.Device) {
		for i := range found {
			if found[i].Addr == dv.Addr {
				if dv.Name == "" {
					dv.Name = found[i].Name
				}
				found[i] = dv
				return
			}
		}
		found = append(found, dv)
	}
	deadline := time.Duration(units)*1280*time.Millisecond + 5*time.Second
loop:
	for {
		e, err := h.next(w, deadline)
		if err != nil {
			return found, err
		}
		code, p := e[0], e[1:]
		switch code {
		case hci.EventInquiryComplete:
			break loop
		case hci.EventInquiryResult:
			for i := 0; i < int(p[0]) && 1+14*(i+1) <= len(p); i++ {
				r := p[1+14*i:]
				add(classic.Device{Addr: addrOf(r), Class: class(r[9:]), PageScanRepetition: r[6], ClockOffset: le16(r[12:])})
			}
		case hci.EventInquiryResultRSSI:
			for i := 0; i < int(p[0]) && 1+14*(i+1) <= len(p); i++ {
				r := p[1+14*i:]
				add(classic.Device{Addr: addrOf(r), Class: class(r[8:]), PageScanRepetition: r[6], ClockOffset: le16(r[11:]), RSSI: int8(r[13])})
			}
		case hci.EventExtendedInquiryResult:
			if len(p) >= 15 {
				r := p[1:]
				add(classic.Device{Addr: addrOf(r), Class: class(r[8:]), PageScanRepetition: r[6], ClockOffset: le16(r[11:]), RSSI: int8(r[13]), Name: eirName(r[14:])})
			}
		}
	}
	for i := range found {
		if found[i].Name == "" {
			if n, err := h.RemoteName(found[i]); err == nil {
				found[i].Name = n
			}
		}
	}
	return found, nil
}

func class(b []byte) uint32 { return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 }

// RemoteName asks a device for its name.
func (h *Host) RemoteName(d classic.Device) (string, error) {
	w := h.watch(1, func(code byte, p []byte) bool {
		return code == hci.EventRemoteNameComplete && len(p) >= 7 && addrOf(p[1:7]) == d.Addr
	})
	defer h.unwatch(w)
	p := make([]byte, 10)
	copy(p, d.Addr[:])
	p[6] = d.PageScanRepetition
	putLE16(p[8:], d.ClockOffset|0x8000)
	if _, err := h.Command(opRemoteNameRequest, p); err != nil {
		return "", err
	}
	e, err := h.next(w, 10*time.Second)
	if err != nil {
		return "", err
	}
	if e[1] != 0 {
		return "", Status(e[1])
	}
	name := e[8:]
	for i, b := range name {
		if b == 0 {
			name = name[:i]
			break
		}
	}
	return string(name), nil
}

// Connect opens an ACL link to a, or returns the one that is up.
func (h *Host) Connect(a classic.Addr) (*Conn, error) {
	if c := h.Conn(a); c != nil {
		return c, nil
	}
	w := h.watch(1, func(code byte, p []byte) bool {
		return code == hci.EventConnComplete && len(p) >= 9 && addrOf(p[3:9]) == a
	})
	defer h.unwatch(w)
	p := make([]byte, 13)
	copy(p, a[:])
	putLE16(p[6:], 0xCC18) // DM1, DH1, DM3, DH3, DM5, DH5
	p[8] = 0x01            // page scan repetition R1
	if !h.KeepCentral {
		p[12] = 0x01 // the device may take the central role
	}
	if _, err := h.Command(opCreateConnection, p); err != nil {
		return h.existing(a, err)
	}
	e, err := h.next(w, 15*time.Second)
	if err != nil {
		return nil, err
	}
	if e[1] != 0 {
		return h.existing(a, Status(e[1]))
	}
	h.mu.Lock()
	c := h.conns[le16(e[2:])&0x0FFF]
	h.mu.Unlock()
	if c == nil {
		return nil, errors.New("hcihost: the link went at once")
	}
	return c, nil
}

// existing returns the link to a when err says it already exists. The device
// paged us at the same time and its link is not reported yet.
func (h *Host) existing(a classic.Addr, err error) (*Conn, error) {
	if err != Status(0x0B) {
		return nil, err
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if c := h.Conn(a); c != nil {
			return c, nil
		}
	}
	return nil, err
}

// SetSupervisionTimeout sets the link supervision timeout. Only the central
// may set it.
func (c *Conn) SetSupervisionTimeout(d time.Duration) error {
	slots := min(max(d/(625*time.Microsecond), 1), 0xFFFF)
	p := make([]byte, 4)
	putLE16(p, c.Handle)
	putLE16(p[2:], uint16(slots))
	_, err := c.h.Command(opWriteLinkSupervision, p)
	return err
}

// TakeCentral asks for a role switch so that this side becomes the central.
func (c *Conn) TakeCentral() error {
	h := c.h
	policy := func(v byte) error {
		_, err := h.Command(opWriteLinkPolicy, []byte{byte(c.Handle), byte(c.Handle >> 8), v, 0})
		return err
	}
	if err := policy(byte(h.LinkPolicy) | 0x01); err != nil {
		return err
	}
	defer policy(byte(h.LinkPolicy))
	w := h.watch(1, func(code byte, p []byte) bool {
		return code == hci.EventRoleChange && len(p) >= 8 && addrOf(p[1:7]) == c.Addr
	})
	defer h.unwatch(w)
	p := make([]byte, 7)
	copy(p, c.Addr[:])
	if _, err := h.Command(opSwitchRole, p); err != nil {
		return err
	}
	e, err := c.wait(w, 5*time.Second)
	if err != nil {
		return err
	}
	if e[1] != 0 {
		return Status(e[1])
	}
	if e[8] != 0 {
		return errors.New("hcihost: the device kept the central role")
	}
	return nil
}

// Sniff asks for sniff mode, with intervals in 625 µs slots. It needs bit 2
// of Host.LinkPolicy.
func (c *Conn) Sniff(maxSlots, minSlots, attempt, timeout uint16) error {
	p := make([]byte, 10)
	putLE16(p, c.Handle)
	putLE16(p[2:], maxSlots)
	putLE16(p[4:], minSlots)
	putLE16(p[6:], attempt)
	putLE16(p[8:], timeout)
	_, err := c.h.Command(opSniffMode, p)
	return err
}

// ExitSniff returns the link to active mode.
func (c *Conn) ExitSniff() error {
	_, err := c.h.Command(opExitSniffMode, handleParams(c.Handle))
	return err
}

// RSSI is the RSSI of the link in dB relative to the golden receive power
// range, not in dBm. See Core v5.4 Vol 4 Part E section 7.5.4.
func (c *Conn) RSSI() (int8, error) {
	ret, err := c.h.Command(opReadRSSI, handleParams(c.Handle))
	if err != nil {
		return 0, err
	}
	if len(ret) < 3 {
		return 0, errors.New("hcihost: short RSSI reply")
	}
	return int8(ret[2]), nil
}

// DisconnectAll ends every link at once, so that devices notice before their
// timeout.
func (h *Host) DisconnectAll() {
	h.mu.Lock()
	conns := make([]*Conn, 0, len(h.conns))
	for _, c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		h.Command(opDisconnect, []byte{byte(c.Handle), byte(c.Handle >> 8), 0x15}) // powering off
	}
}

func (c *Conn) wait(w *waiter, d time.Duration) ([]byte, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case p := <-w.ch:
		return p, nil
	case <-t.C:
		return nil, errTimeout
	case <-c.closed:
		return nil, c.Reason()
	}
}

// Close ends the link and waits for it to go.
func (c *Conn) Close() error {
	select {
	case <-c.closed:
		return nil
	default:
	}
	if _, err := c.h.Command(opDisconnect, []byte{byte(c.Handle), byte(c.Handle >> 8), 0x13}); err != nil {
		return err
	}
	select {
	case <-c.closed:
	case <-time.After(5 * time.Second):
	}
	return nil
}

// ErrLinkGone is returned when sending on an ended link.
var ErrLinkGone = errors.New("hcihost: link gone")

// ErrLinkStuck is returned when the controller gives no buffer back. The link
// is ended.
var ErrLinkStuck = errors.New("hcihost: link stuck (the controller sends nothing)")

// Send sends one L2CAP packet, header included, in as many ACL packets as it
// needs.
func (c *Conn) Send(pdu []byte) error {
	if len(pdu) < 4 {
		return errors.New("hcihost: L2CAP packet without a header")
	}
	select {
	case <-c.closed:
		return ErrLinkGone
	default:
	}
	switch err := c.h.hci.SendACLPacket(c.Handle, le16(pdu[2:]), pdu[4:]); err {
	case nil:
		return nil
	case hci.ErrDisconnected:
		return ErrLinkGone
	case hci.ErrTimeout:
		// End the link, so that the controller drops its buffers.
		go c.Close()
		return ErrLinkStuck
	default:
		return err
	}
}

// MaxSend is the number of L2CAP bytes that fit in one ACL packet.
func (h *Host) MaxSend() int {
	if h.hci == nil {
		return 0
	}
	return int(h.hci.BREDRDataLength())
}
