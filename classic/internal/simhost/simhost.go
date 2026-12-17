// SPDX-License-Identifier: BSD-3-Clause

// Package simhost brings up an hcihost.Host on a simulated controller for
// tests, with a poll loop like the one of the adapter.
package simhost

import (
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/sim"
	"tinygo.org/x/bluetooth/hci"
)

// New makes a host on c. Setup, if not nil, runs before Init. The poll loop
// and the controller stop at the end of the test.
func New(t testing.TB, c *sim.Controller, keys classic.KeyStore, setup func(*hcihost.Host)) *hcihost.Host {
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
	h := hcihost.New(x, keys)
	if setup != nil {
		setup(h)
	}
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	return h
}
