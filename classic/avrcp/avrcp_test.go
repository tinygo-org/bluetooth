// SPDX-License-Identifier: BSD-3-Clause

package avrcp

import (
	"sync"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

func TestSetVolumeOrder(t *testing.T) {
	air := sim.NewAir()
	var phone, spk *Agent
	var pm *l2cap.Mux
	ph := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 6}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = l2cap.New(h)
		phone = New(pm)
	})
	sh := simhost.New(t, air.Controller(classic.Addr{6, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		spk = New(l2cap.New(h))
		h.Discoverable = true
	})
	var mu sync.Mutex
	var got []byte
	// The first value is slow to apply, so the others come in meanwhile.
	gate := make(chan struct{})
	spk.OnSetVolume = func(v byte) {
		if v == 1 {
			<-gate
		}
		mu.Lock()
		got = append(got, v)
		mu.Unlock()
	}
	c, err := ph.Connect(sh.Addr())
	if err != nil {
		t.Fatal(err)
	}
	s, err := phone.Connect(pm.Link(c))
	if err != nil {
		t.Fatal(err)
	}
	for v := byte(1); v <= 40; v++ {
		if _, err := s.SetVolume(v); err != nil {
			t.Fatal(err)
		}
	}
	close(gate)
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Fatalf("out of order: %v", got)
		}
	}
	if len(got) == 0 || got[len(got)-1] != 40 {
		t.Fatalf("last volume: %v", got)
	}
}

// With QuickSetVolume every volume is told, in order, none skipped.
func TestQuickSetVolume(t *testing.T) {
	air := sim.NewAir()
	var phone, spk *Agent
	var pm *l2cap.Mux
	ph := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 7}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = l2cap.New(h)
		phone = New(pm)
	})
	sh := simhost.New(t, air.Controller(classic.Addr{7, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		spk = New(l2cap.New(h))
		h.Discoverable = true
	})
	var mu sync.Mutex
	var got []byte
	spk.QuickSetVolume = true
	spk.OnSetVolume = func(v byte) {
		mu.Lock()
		got = append(got, v)
		mu.Unlock()
	}
	c, err := ph.Connect(sh.Addr())
	if err != nil {
		t.Fatal(err)
	}
	s, err := phone.Connect(pm.Link(c))
	if err != nil {
		t.Fatal(err)
	}
	for v := byte(1); v <= 40; v++ {
		if _, err := s.SetVolume(v); err != nil {
			t.Fatal(err)
		}
	}
	// The answer is sent before OnSetVolume is called, so wait for the last.
	for i := 0; i < 100; i++ {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 40 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 40 {
		t.Fatalf("got %d volumes, want 40: %v", len(got), got)
	}
	for i, v := range got {
		if v != byte(i+1) {
			t.Fatalf("out of order: %v", got)
		}
	}
	if spk.Volume() != 40 {
		t.Fatalf("volume %d, want 40", spk.Volume())
	}
}
