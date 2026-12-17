// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"bytes"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/sim"
	"tinygo.org/x/bluetooth/hci"
)

var (
	picoAddr    = classic.Addr{0x01, 0x00, 0x00, 0x43, 0xCC, 0x28}
	speakerAddr = classic.Addr{0x66, 0x55, 0x44, 0x33, 0x22, 0x11}
)

// newHost brings up a host on a simulated controller, with a poll loop like
// the adapter's.
func newHost(t *testing.T, c *sim.Controller, keys classic.KeyStore, setup func(*Host)) *Host {
	t.Helper()
	x := hci.NewStack(c).HCI
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			x.Poll()
			time.Sleep(time.Millisecond)
		}
	}()
	t.Cleanup(func() { close(stop); <-done; c.Close() })
	if err := x.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := x.SetEventMask(0x3FFFFFFFFFFFFFFF); err != nil {
		t.Fatal(err)
	}
	h := New(x, keys)
	if setup != nil {
		setup(h)
	}
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	return h
}

// pair makes a source host and a speaker host on one air.
func pair(t *testing.T) (*sim.Air, *Host, *Host, *sim.Controller) {
	t.Helper()
	air := sim.NewAir()
	pc := air.Controller(picoAddr)
	pico := newHost(t, pc, classic.MemKeys{}, nil)
	spk := newHost(t, air.Controller(speakerAddr), classic.MemKeys{}, func(h *Host) {
		h.Name = "Portable speaker"
		h.Class = classic.ClassLoudspeaker
		h.Discoverable = true
	})
	return air, pico, spk, pc
}

func TestFindAndConnect(t *testing.T) {
	_, pico, spk, pc := pair(t)
	if pico.Addr() != picoAddr {
		t.Fatalf("addr %s", pico.Addr())
	}
	got := make(chan []byte, 32)
	spk.OnConnect = func(c *Conn) {
		c.Data = func(p []byte) { got <- append([]byte(nil), p...) }
	}
	ds, err := pico.Inquiry(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Addr != speakerAddr || ds[0].Name != "Portable speaker" || !ds[0].Audio() {
		t.Fatalf("found %+v", ds)
	}
	if n, err := pico.RemoteName(ds[0]); err != nil || n != "Portable speaker" {
		t.Fatalf("RemoteName = %q, %v", n, err)
	}
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if !pico.Connected(speakerAddr) || pico.Conn(speakerAddr) != c {
		t.Fatal("the link is not known")
	}

	// An L2CAP packet longer than an ACL packet arrives whole.
	pdu := make([]byte, 4+3000)
	pdu[0], pdu[1] = 3000&0xFF, 3000>>8
	pdu[2] = 0x40
	for i := 4; i < len(pdu); i++ {
		pdu[i] = byte(i)
	}
	for i := 0; i < 20; i++ {
		if err := c.Send(pdu); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 20; i++ {
		select {
		case p := <-got:
			if !bytes.Equal(p, pdu) {
				t.Fatalf("packet %d differs (%d bytes)", i, len(p))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("packet %d did not come", i)
		}
	}
	if pc.Overrun != 0 {
		t.Fatalf("%d ACL packets sent without a free buffer", pc.Overrun)
	}

	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Closed():
	default:
		t.Fatal("the link is still open")
	}
	if c.Reason() != Status(0x16) {
		t.Fatalf("reason %v", c.Reason())
	}
	if err := c.Send(pdu); err != ErrLinkGone {
		t.Fatalf("Send after Close = %v", err)
	}
}

func TestNoSpeaker(t *testing.T) {
	_, pico, _, _ := pair(t)
	_, err := pico.Connect(classic.Addr{9, 9, 9, 9, 9, 9})
	if err != Status(0x04) {
		t.Fatalf("got %v, want page timeout", err)
	}
}

// Admit turns a device away and OnTurnedAway is told.
func TestAdmitTurnsAway(t *testing.T) {
	air, pico, spk, _ := pair(t)
	other := classic.Addr{0x66, 0x55, 0x44, 0x33, 0x22, 0x12}
	away := make(chan classic.Addr, 4)
	pico.Admit = func(a classic.Addr) bool { return a == speakerAddr }
	pico.OnTurnedAway = func(a classic.Addr) { away <- a }
	oh := newHost(t, air.Controller(other), classic.MemKeys{}, nil)
	if _, err := oh.Connect(picoAddr); err != Status(0x0F) {
		t.Fatalf("turned away device: %v, want rejected (0x0F)", err)
	}
	select {
	case a := <-away:
		if a != other {
			t.Fatalf("OnTurnedAway told %s", a)
		}
	case <-time.After(time.Second):
		t.Fatal("OnTurnedAway not told")
	}
	if pico.Connected(other) {
		t.Fatal("a link to the turned away device is up")
	}
	if _, err := spk.Connect(picoAddr); err != nil {
		t.Fatalf("the admitted device could not connect: %v", err)
	}
}

// Crossing pages give one link, and the retry of the loser finds it.
func TestBothPageAtOnce(t *testing.T) {
	for i := 0; i < 10; i++ {
		_, pico, spk, _ := pair(t)
		errs := make(chan error, 2)
		go func() { _, err := pico.Connect(speakerAddr); errs <- err }()
		go func() { _, err := spk.Connect(picoAddr); errs <- err }()
		<-errs
		<-errs
		if _, err := pico.Connect(speakerAddr); err != nil {
			t.Fatalf("run %d: connecting again: %v", i, err)
		}
		if _, err := spk.Connect(picoAddr); err != nil {
			t.Fatalf("run %d: connecting back: %v", i, err)
		}
		if pico.Conn(speakerAddr).Handle == 0 || spk.Conn(picoAddr) == nil {
			t.Fatalf("run %d: no link", i)
		}
	}
}

func TestSetScanAndName(t *testing.T) {
	_, pico, spk, _ := pair(t)
	if err := spk.SetScan(true, false); err != nil {
		t.Fatal(err)
	}
	if ds, err := pico.Inquiry(time.Second); err != nil || len(ds) != 0 {
		t.Fatalf("found %+v, %v while not discoverable", ds, err)
	}
	if err := spk.SetScan(true, true); err != nil {
		t.Fatal(err)
	}
	if err := spk.SetName("Kitchen"); err != nil {
		t.Fatal(err)
	}
	ds, err := pico.Inquiry(time.Second)
	if err != nil || len(ds) != 1 || ds[0].Name != "Kitchen" {
		t.Fatalf("found %+v, %v", ds, err)
	}
}

func TestEIR(t *testing.T) {
	b := eir("Speaker", []uint16{0x110A, 0x110C})
	if len(b) != 241 {
		t.Fatalf("length %d", len(b))
	}
	want := []byte{0, 5, 0x03, 0x0A, 0x11, 0x0C, 0x11, 8, 0x09, 'S', 'p', 'e', 'a', 'k', 'e', 'r'}
	if !bytes.Equal(b[:len(want)], want) {
		t.Fatalf("eir % x", b[:len(want)])
	}
	if n := eirName(b[1:]); n != "Speaker" {
		t.Fatalf("eirName = %q", n)
	}
	if n := eirName([]byte{4, 0x08, 'a', 'b', 'c'}); n != "abc" {
		t.Fatalf("short name = %q", n)
	}
}

func TestWiFiChannelBad(t *testing.T) {
	var bad [79]bool
	WiFiChannelBad(&bad, 6) // 2437 MHz
	n := 0
	for k, b := range bad {
		if b {
			n++
			if f := 2402 + k; f < 2426 || f > 2448 {
				t.Fatalf("marked %d MHz", f)
			}
		}
	}
	if n != 23 {
		t.Fatalf("marked %d channels", n)
	}
}
