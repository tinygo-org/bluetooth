// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"sync"
	"testing"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/sim"
	"tinygo.org/x/bluetooth/hci"
)

func pairWithKeys(t *testing.T, legacy bool, setup func(pico, spk *Host)) (*Host, *Host) {
	t.Helper()
	air := sim.NewAir()
	pc, sc := air.Controller(picoAddr), air.Controller(speakerAddr)
	pc.Legacy, sc.Legacy = legacy, legacy
	pico := newHost(t, pc, classic.MemKeys{}, nil)
	spk := newHost(t, sc, classic.MemKeys{}, nil)
	if setup != nil {
		setup(pico, spk)
	}
	return pico, spk
}

func TestSecurePairsAndReconnects(t *testing.T) {
	pico, spk := pairWithKeys(t, false, nil)
	var mu sync.Mutex
	seen := map[byte]bool{}
	pico.OnLinkEvent = func(code byte, p []byte) {
		mu.Lock()
		seen[code] = true
		mu.Unlock()
	}

	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Secure(); err != nil {
		t.Fatal("pairing:", err)
	}
	key, _ := pico.key(speakerAddr)
	if k, ok := spk.key(picoAddr); !ok || k != key {
		t.Fatal("the keys were not kept on both sides")
	}
	mu.Lock()
	for _, e := range []byte{hci.EventLinkKeyRequest, hci.EventIOCapabilityRequest, hci.EventSimplePairingComplete, hci.EventLinkKeyNotification} {
		if !seen[e] {
			t.Errorf("OnLinkEvent missed event %#x", e)
		}
	}
	mu.Unlock()
	c.Close()

	// Again with the key, then with a speaker that forgot it.
	for _, forget := range []bool{false, true} {
		if forget {
			spk.Forget(picoAddr)
		}
		c, err = pico.Connect(speakerAddr)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Secure(); err != nil {
			t.Fatalf("again (speaker forgot: %v): %v", forget, err)
		}
		c.Close()
		if k, _ := pico.key(speakerAddr); (k != key) != forget {
			t.Fatalf("speaker forgot: %v, key changed: %v", forget, k != key)
		}
	}
}

func TestSecureLegacyPIN(t *testing.T) {
	pico, _ := pairWithKeys(t, true, func(pico, spk *Host) {
		pico.PINs = []string{"1234"}
		spk.PINs = []string{"1234"}
	})
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Secure(); err != nil {
		t.Fatal(err)
	}
}

func TestSecureLegacyWrongPIN(t *testing.T) {
	pico, _ := pairWithKeys(t, true, func(pico, spk *Host) {
		pico.PINs = []string{"1234"}
	})
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Secure(); err != Status(0x05) {
		t.Fatalf("Secure = %v, want authentication failure", err)
	}
	if pico.Paired(speakerAddr) {
		t.Fatal("a key was kept")
	}
}

func TestPairableRefuses(t *testing.T) {
	pico, spk := pairWithKeys(t, false, func(pico, spk *Host) {
		spk.Pairable = func(classic.Addr) bool { return false }
	})
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Secure(); err != Status(0x18) {
		t.Fatalf("Secure = %v, want pairing not allowed", err)
	}
	if spk.Paired(picoAddr) {
		t.Fatal("the speaker kept a key")
	}
}

func TestPairAnew(t *testing.T) {
	pico, _ := pairWithKeys(t, false, nil)
	c, err := pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Secure(); err != nil {
		t.Fatal(err)
	}
	c.Close()
	key, _ := pico.key(speakerAddr)

	pico.PairAnew = func(classic.Addr) bool { return true }
	c, err = pico.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Secure(); err != nil {
		t.Fatal(err)
	}
	if k, _ := pico.key(speakerAddr); k == key {
		t.Fatal("PairAnew kept the old key")
	}
}
