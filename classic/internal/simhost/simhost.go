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

// Begin makes a host on c and starts its poll loop, but does not call Init.
// Stop ends the poll loop and closes the controller.
func Begin(c *sim.Controller, keys classic.KeyStore) (h *hcihost.Host, stop func(), err error) {
	x := hci.NewStack(c).HCI
	quit := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-quit:
				return
			default:
			}
			x.Poll()
			time.Sleep(time.Millisecond)
		}
	}()
	stop = func() {
		select {
		case <-quit:
		default:
			close(quit)
			<-done
			c.Close()
		}
	}
	if err := x.Reset(); err != nil {
		stop()
		return nil, nil, err
	}
	if err := x.SetEventMask(0x3FFFFFFFFFFFFFFF); err != nil {
		stop()
		return nil, nil, err
	}
	return hcihost.New(x, keys), stop, nil
}

// NewHost is Begin for a test. It stops at the end of the test.
func NewHost(t testing.TB, c *sim.Controller, keys classic.KeyStore) *hcihost.Host {
	t.Helper()
	h, stop, err := Begin(c, keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return h
}

// New is NewHost followed by setup, if not nil, and Init.
func New(t testing.TB, c *sim.Controller, keys classic.KeyStore, setup func(*hcihost.Host)) *hcihost.Host {
	t.Helper()
	h := NewHost(t, c, keys)
	if setup != nil {
		setup(h)
	}
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	return h
}
