// SPDX-License-Identifier: BSD-3-Clause

package l2cap

import (
	"bytes"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/sim"
)

func TestChannel(t *testing.T) {
	air := sim.NewAir()
	var pm, sm *Mux
	pico := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 6}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = New(h)
	})
	spk := simhost.New(t, air.Controller(classic.Addr{6, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		sm = New(h)
		sm.MTU = 895
		h.Discoverable = true
	})
	// The speaker echoes what comes in.
	sm.Listen(PSMAVDTP, func(ch *Channel) {
		for {
			p, err := ch.Read(0)
			if err != nil {
				return
			}
			_ = ch.Send(p)
		}
	})
	c, err := pico.Connect(spk.Addr())
	if err != nil {
		t.Fatal(err)
	}
	l := pm.Link(c)
	ch, err := l.Open(PSMAVDTP)
	if err != nil {
		t.Fatal(err)
	}
	if ch.RemoteMTU != 895 {
		t.Fatalf("remote MTU %d", ch.RemoteMTU)
	}
	if _, err := l.Open(0x1001); err != ConnError(2) {
		t.Fatalf("unknown PSM: %v", err)
	}
	msg := bytes.Repeat([]byte("echo me "), 80) // 640 bytes
	for i := 0; i < 50; i++ {
		if err := ch.Send(msg); err != nil {
			t.Fatal(err)
		}
		p, err := ch.Read(5 * time.Second)
		if err != nil || !bytes.Equal(p, msg) {
			t.Fatalf("echo %d: %v", i, err)
		}
	}
	if err := ch.Send(make([]byte, 900)); err != ErrTooBig {
		t.Fatalf("too big: %v", err)
	}
	if err := ch.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch.Closed():
	default:
		t.Fatal("not closed")
	}
	// Channels close with the link.
	ch, err = l.Open(PSMAVDTP)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	select {
	case <-ch.Closed():
	case <-time.After(2 * time.Second):
		t.Fatal("channel stayed open without its link")
	}
}
