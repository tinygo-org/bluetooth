// SPDX-License-Identifier: BSD-3-Clause

package a2dp_test

import (
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/sim"
	"tinygo.org/x/bluetooth/classic/sim/speaker"
)

// pairedSetup is a source and speaker paired before, now disconnected.
func pairedSetup(t *testing.T) (*a2dp.Source, classic.MemKeys, *speaker.Speaker) {
	t.Helper()
	air := sim.NewAir()
	spk, err := speaker.New(air, speakerAddr, "Home speaker")
	if err != nil {
		t.Fatal(err)
	}
	pc := air.Controller(picoAddr)
	keys := classic.MemKeys{}
	h := simhost.NewHost(t, pc, keys)
	h.Name = "Test source"
	src := a2dp.NewSource(h)
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close(); spk.Close() })
	st, err := src.Connect(speakerAddr)
	if err != nil {
		t.Fatal("first connect:", err)
	}
	play(t, st, tone(200*time.Millisecond), nil)
	st.Close()
	if c, err := src.Host.Connect(speakerAddr); err == nil {
		c.Close()
		<-c.Closed()
	}
	if len(keys) != 1 || len(spk.Keys) != 1 {
		t.Fatalf("keys after pairing: source %d, speaker %d", len(keys), len(spk.Keys))
	}
	time.Sleep(100 * time.Millisecond)
	return src, keys, spk
}

// connectSoon is src.Connect, which must succeed within d.
func connectSoon(t *testing.T, src *a2dp.Source, d time.Duration) {
	t.Helper()
	start := time.Now()
	st, err := src.Connect(speakerAddr)
	if err != nil {
		t.Fatalf("connect after %v: %v", time.Since(start).Round(time.Millisecond), err)
	}
	if took := time.Since(start); took > d {
		t.Fatalf("connected only after %v", took.Round(time.Millisecond))
	}
	if !st.Streaming() {
		t.Fatal("the stream doesn't play")
	}
	play(t, st, tone(200*time.Millisecond), nil)
}

// The source takes over a stream the speaker set up itself.
func TestSpeakerCallsFirst(t *testing.T) {
	src, keys, spk := pairedSetup(t)
	if err := spk.Call(picoAddr); err != nil {
		t.Fatal("the speaker's call:", err)
	}
	connectSoon(t, src, time.Second)
	if st := spk.Stats(); !st.Started {
		t.Fatal("the speaker played nothing")
	}
	if len(keys) != 1 || len(spk.Keys) != 1 {
		t.Fatalf("keys: source %d, speaker %d; both must stay paired", len(keys), len(spk.Keys))
	}
}

// Both call at once: the source still plays and no key is lost.
func TestBothCallAtOnce(t *testing.T) {
	for _, lead := range []time.Duration{0, 5 * time.Millisecond, -5 * time.Millisecond} {
		t.Run(lead.String(), func(t *testing.T) {
			src, keys, spk := pairedSetup(t)
			done := make(chan error, 1)
			go func() {
				if lead > 0 {
					time.Sleep(lead)
				}
				done <- spk.Call(picoAddr)
			}()
			if lead < 0 {
				time.Sleep(-lead)
			}
			connectSoon(t, src, 6*time.Second)
			select {
			case <-done: // the speaker's own setup may lose: the source's stream plays
			case <-time.After(5 * time.Second):
			}
			if len(keys) != 1 || len(spk.Keys) != 1 {
				t.Fatalf("keys: source %d, speaker %d; both must stay paired", len(keys), len(spk.Keys))
			}
		})
	}
}

// A failed pairing must not delete the source's key.
func TestFailedPairingKeepsTheKey(t *testing.T) {
	src, keys, spk := pairedSetup(t)
	kept := keys[speakerAddr]
	delete(spk.Keys, picoAddr)                                   // the speaker forgot us...
	spk.Host.Pairable = func(classic.Addr) bool { return false } // ...and isn't in pairing mode
	if _, err := src.Connect(speakerAddr); err == nil {
		t.Fatal("connected to a speaker that can't pair")
	}
	if k, ok := keys[speakerAddr]; !ok || k != kept {
		t.Fatal("the source lost the speaker's key on a failed pairing")
	}
}
