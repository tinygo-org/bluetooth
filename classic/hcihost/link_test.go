// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"strings"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/hci"
)

func TestStatusError(t *testing.T) {
	for _, s := range []Status{0x02, 0x04, 0x05, 0x06, 0x08, 0x0B, 0x0C, 0x0F, 0x13, 0x16} {
		if msg := s.Error(); !strings.HasPrefix(msg, "hcihost: ") || strings.Contains(msg, "controller error") {
			t.Fatalf("%#x: %q", byte(s), msg)
		}
	}
	if msg := Status(0x3E).Error(); msg != "hcihost: controller error 0x3e" {
		t.Fatalf("unknown code: %q", msg)
	}
}

func TestLinkSettings(t *testing.T) {
	_, pico, spk, pc := pair(t)
	pc.RSSI = -9
	modes := make(chan byte, 4)
	pico.OnModeChange = func(handle uint16, status, mode byte, interval uint16) { modes <- mode }
	roles := make(chan bool, 2)
	spk.OnRoleChange = func(a classic.Addr, status byte, central bool) { roles <- central }
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}

	if n := pico.MaxSend(); n <= 0 {
		t.Fatalf("MaxSend = %d", n)
	}
	if err := c.Send([]byte{1, 2}); err == nil {
		t.Fatal("a packet without a header was sent")
	}
	if err := c.SetSupervisionTimeout(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if got := pc.Supervision(); got != 8000 {
		t.Fatalf("supervision %d slots, want 8000", got)
	}
	if rssi, err := c.RSSI(); err != nil || rssi != -9 {
		t.Fatalf("RSSI = %d, %v", rssi, err)
	}

	mode := func(want byte) {
		t.Helper()
		select {
		case m := <-modes:
			if m != want {
				t.Fatalf("mode %d, want %d", m, want)
			}
		case <-time.After(time.Second):
			t.Fatal("no mode change")
		}
	}
	if err := c.Sniff(0x320, 0x200, 4, 1); err != nil {
		t.Fatal(err)
	}
	mode(0x02)
	if err := c.ExitSniff(); err != nil {
		t.Fatal(err)
	}
	mode(0x00)

	if err := c.TakeCentral(); err != nil {
		t.Fatal(err)
	}
	select {
	case central := <-roles:
		if central {
			t.Fatal("the speaker became central")
		}
	case <-time.After(time.Second):
		t.Fatal("the speaker was not told of the role change")
	}
}

// Commands on a link that went fail with unknown connection.
func TestLinkSettingsAfterClose(t *testing.T) {
	_, pico, _, _ := pair(t)
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
	if err := c.Sniff(0x320, 0x200, 4, 1); err != Status(0x02) {
		t.Fatalf("Sniff = %v", err)
	}
	if err := c.ExitSniff(); err != Status(0x02) {
		t.Fatalf("ExitSniff = %v", err)
	}
	if _, err := c.RSSI(); err != Status(0x02) {
		t.Fatalf("RSSI = %v", err)
	}
	if err := c.TakeCentral(); err != Status(0x02) {
		t.Fatalf("TakeCentral = %v", err)
	}
}

func TestSetAFHChannels(t *testing.T) {
	_, pico, _, _ := pair(t)
	var bad [79]bool
	WiFiChannelBad(&bad, 6)
	if err := pico.SetAFHChannels(bad); err != nil {
		t.Fatal(err)
	}
	for k := range bad[:60] {
		bad[k] = true
	}
	if err := pico.SetAFHChannels(bad); err == nil {
		t.Fatal("19 good channels were taken")
	}
}

func TestDropOthersAndDisconnectAll(t *testing.T) {
	air, pico, _, _ := pair(t)
	other := classic.Addr{0x66, 0x55, 0x44, 0x33, 0x22, 0x12}
	newHost(t, air.Controller(other), classic.MemKeys{}, func(h *Host) { h.Discoverable = true })
	keep, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	drop, err := pico.Connect(other)
	if err != nil {
		t.Fatal(err)
	}
	pico.DropOthers(speakerAddr)
	select {
	case <-drop.Closed():
	default:
		t.Fatal("the other link is still up")
	}
	if !pico.Connected(speakerAddr) {
		t.Fatal("the kept link went")
	}

	pico.DisconnectAll()
	select {
	case <-keep.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("the link is still up")
	}
	if keep.Reason() != Status(0x16) {
		t.Fatalf("reason %v", keep.Reason())
	}
}

// Connect finds the link the controller has but the host does not know yet.
func TestConnectFindsLinkReportedLate(t *testing.T) {
	_, pico, _, _ := pair(t)
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	pico.mu.Lock()
	delete(pico.conns, c.Handle)
	pico.mu.Unlock()
	go func() {
		time.Sleep(50 * time.Millisecond)
		pico.mu.Lock()
		pico.conns[c.Handle] = c
		pico.mu.Unlock()
	}()
	if got, err := pico.Connect(speakerAddr); err != nil || got != c {
		t.Fatalf("Connect = %p, %v, want %p", got, err, c)
	}
}

// Inquiry takes all three result events. A result without a name keeps the
// name an earlier one gave.
func TestInquiryResultKinds(t *testing.T) {
	_, pico, _, _ := pair(t)
	a := classic.Addr{1, 2, 3, 4, 5, 6}
	b := classic.Addr{7, 8, 9, 10, 11, 12}
	go func() {
		for {
			pico.mu.Lock()
			n := len(pico.waiters)
			pico.mu.Unlock()
			if n > 0 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		eir := make([]byte, 255)
		eir[0] = 1
		copy(eir[1:], a[:])
		eir[15], eir[16], eir[17] = 2, 0x09, 'A'
		pico.deliver(hci.EventExtendedInquiryResult, eir)

		r := make([]byte, 15)
		r[0] = 1
		copy(r[1:], a[:])
		r[10], r[11], r[12] = 0x14, 0x04, 0x24 // loudspeaker
		pico.deliver(hci.EventInquiryResult, r)

		copy(r[1:], b[:])
		r[9], r[10], r[11] = 0x14, 0x04, 0x24
		r[14] = 0xD8 // -40
		pico.deliver(hci.EventInquiryResultRSSI, r)
	}()
	ds, err := pico.Inquiry(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got := map[classic.Addr]classic.Device{}
	for _, d := range ds {
		got[d.Addr] = d
	}
	if d := got[a]; d.Name != "A" || d.Class != 0x240414 {
		t.Fatalf("a: %+v", d)
	}
	if d := got[b]; d.Name != "" || d.Class != 0x240414 || d.RSSI != -40 {
		t.Fatalf("b: %+v", d)
	}
	if d := got[speakerAddr]; d.Name != "Portable speaker" {
		t.Fatalf("speaker: %+v", d)
	}
}

func TestConnWait(t *testing.T) {
	h := &Host{}
	c := &Conn{h: h, closed: make(chan struct{}), reason: 0x13}
	w := h.watch(1, matchCodes(hci.EventRoleChange))
	if _, err := c.wait(w, time.Millisecond); err != errTimeout {
		t.Fatalf("no event: %v", err)
	}
	h.unwatch(w)
	close(c.closed)
	w = h.watch(1, matchCodes(hci.EventRoleChange))
	if _, err := c.wait(w, time.Second); err != Status(0x13) {
		t.Fatalf("closed link: %v", err)
	}
	h.unwatch(w)
}
