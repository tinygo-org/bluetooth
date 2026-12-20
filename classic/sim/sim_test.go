// SPDX-License-Identifier: BSD-3-Clause

package sim

import (
	"bytes"
	"encoding/binary"
	"sync"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/hci"
)

var (
	addrA = classic.Addr{0x01, 0x00, 0x00, 0x43, 0xCC, 0x28}
	addrB = classic.Addr{0x66, 0x55, 0x44, 0x33, 0x22, 0x11}
)

// host is an hci.HCI on a simulated controller, with what it was told.
type host struct {
	h      *hci.HCI
	mu     sync.Mutex
	events []byte
	conns  map[byte][]byte
	acl    []byte
	stop   chan struct{}
}

func newHost(t *testing.T, c *Controller) *host {
	t.Helper()
	x := &host{h: hci.NewStack(c).HCI, conns: map[byte][]byte{}, stop: make(chan struct{})}
	x.h.SetEventHandler(func(evt uint8, p []byte) (bool, error) {
		x.mu.Lock()
		x.events = append(x.events, evt)
		x.conns[evt] = append([]byte(nil), p...)
		x.mu.Unlock()
		if evt == hci.EventConnRequest {
			// Accept as central. See Core v5.4 Vol 4 Part E section 7.1.8.
			return true, x.h.SendWithoutResponse(opAcceptConnection, append(append([]byte(nil), p[:6]...), 0x00))
		}
		return true, nil
	})
	x.h.SetClassicACLHandler(func(handle uint16, start bool, data []byte) error {
		x.mu.Lock()
		if start {
			x.acl = x.acl[:0]
		}
		x.acl = append(x.acl, data...)
		x.mu.Unlock()
		return nil
	})
	go func() {
		for {
			select {
			case <-x.stop:
				return
			default:
			}
			x.h.Poll()
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() { close(x.stop); c.Close() })
	return x
}

func (x *host) event(code byte) []byte {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.conns[code]
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestHCIOnTheSimulator(t *testing.T) {
	air := NewAir()
	air.Rate = 0
	ca, cb := air.Controller(addrA), air.Controller(addrB)
	a, b := newHost(t, ca), newHost(t, cb)

	for _, x := range []*host{a, b} {
		if err := x.h.Reset(); err != nil {
			t.Fatal(err)
		}
		if err := x.h.ReadBdAddr(); err != nil {
			t.Fatal(err)
		}
		if err := x.h.ReadBufferSize(); err != nil {
			t.Fatal(err)
		}
		if err := x.h.HostBufferSize(8); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.h.Address().MAC; !bytes.Equal(got[:], addrA[:]) {
		t.Fatalf("address %x", got)
	}

	// B takes pages, then A connects to it.
	if err := b.h.SendCommandWithParams(opWriteScanEnable, []byte{0x02}); err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 13)
	copy(p, addrB[:])
	if err := a.h.SendCommandWithParams(opCreateConnection, p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connection", func() bool {
		return a.event(hci.EventConnComplete) != nil && b.event(hci.EventConnComplete) != nil
	})
	ev := a.event(hci.EventConnComplete)
	if ev[0] != 0 {
		t.Fatalf("connection status %#x", ev[0])
	}
	handle := binary.LittleEndian.Uint16(ev[1:])

	// A PDU larger than the host buffer comes in pieces that fit.
	data := make([]byte, 700)
	for i := range data {
		data[i] = byte(i)
	}
	if err := a.h.SendACLPacket(handle, 0x0040, data); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "data", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.acl) == 4+len(data)
	})
	b.mu.Lock()
	got := append([]byte(nil), b.acl[4:]...)
	b.mu.Unlock()
	if !bytes.Equal(got, data) {
		t.Fatal("data changed on the way")
	}
	if ca.Overrun != 0 {
		t.Fatalf("overrun %d", ca.Overrun)
	}

	if err := a.h.Disconnect(handle); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "disconnection", func() bool { return b.event(hci.EventDisconnComplete) != nil })
	if _, ok := a.h.NextConnectionEvent(); ok {
		t.Fatal("a BR/EDR link reached the LE queue")
	}
}

func TestLinkPolicyCommands(t *testing.T) {
	air := NewAir()
	ca, cb := air.Controller(addrA), air.Controller(addrB)
	ca.RSSI = -7
	a, b := newHost(t, ca), newHost(t, cb)
	for _, x := range []*host{a, b} {
		if err := x.h.Reset(); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.h.SendCommandWithParams(opWriteScanEnable, []byte{0x02}); err != nil {
		t.Fatal(err)
	}
	p := make([]byte, 13)
	copy(p, addrB[:])
	if err := a.h.SendCommandWithParams(opCreateConnection, p); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connection", func() bool {
		return a.event(hci.EventConnComplete) != nil && b.event(hci.EventConnComplete) != nil
	})
	h := a.event(hci.EventConnComplete)[1:3]
	cmd := func(op uint16, p ...byte) (byte, []byte) {
		t.Helper()
		resp := make([]byte, 16)
		st, n, err := a.h.Command(op, p, resp)
		if err != nil {
			t.Fatal(err)
		}
		return st, resp[:n]
	}

	if st, r := cmd(opReadRSSI, h...); st != 0 || len(r) != 3 || int8(r[2]) != -7 {
		t.Fatalf("Read RSSI = %#x % x", st, r)
	}
	if st, _ := cmd(opReadRSSI, 0x7F, 0x0F); st != 0x02 {
		t.Fatalf("Read RSSI of no link = %#x", st)
	}
	if st, r := cmd(opWriteLinkPolicy, h[0], h[1], 0x05, 0); st != 0 || !bytes.Equal(r, h) {
		t.Fatalf("Write Link Policy = %#x % x", st, r)
	}
	if st, _ := cmd(opSetAFHClassification, make([]byte, 10)...); st != 0 {
		t.Fatalf("Set AFH = %#x", st)
	}

	if st, _ := cmd(opSniffMode, h[0], h[1], 0x20, 0, 0x10, 0, 1, 0, 0, 0); st != 0 {
		t.Fatalf("Sniff Mode = %#x", st)
	}
	waitFor(t, "sniff", func() bool {
		ea, eb := a.event(hci.EventModeChange), b.event(hci.EventModeChange)
		return len(ea) == 6 && ea[3] == 0x02 && ea[4] == 0x20 && len(eb) == 6 && eb[3] == 0x02
	})
	if st, _ := cmd(opExitSniffMode, h...); st != 0 {
		t.Fatalf("Exit Sniff Mode = %#x", st)
	}
	waitFor(t, "active", func() bool {
		ea, eb := a.event(hci.EventModeChange), b.event(hci.EventModeChange)
		return ea[3] == 0x00 && eb[3] == 0x00
	})
	if st, _ := cmd(opSniffMode, 0x7F, 0x0F, 0x20, 0, 0x10, 0, 1, 0, 0, 0); st != 0x02 {
		t.Fatalf("Sniff Mode of no link = %#x", st)
	}

	if st, _ := cmd(opSwitchRole, append(append([]byte(nil), addrB[:]...), 0x01)...); st != 0 {
		t.Fatalf("Switch Role = %#x", st)
	}
	waitFor(t, "role change", func() bool {
		ea, eb := a.event(hci.EventRoleChange), b.event(hci.EventRoleChange)
		return len(ea) == 8 && ea[7] == 0x01 && classic.Addr(ea[1:7]) == addrB &&
			len(eb) == 8 && eb[7] == 0x00 && classic.Addr(eb[1:7]) == addrA
	})
	if st, _ := cmd(opSwitchRole, 9, 9, 9, 9, 9, 9, 0); st != 0x02 {
		t.Fatalf("Switch Role to no link = %#x", st)
	}
}
