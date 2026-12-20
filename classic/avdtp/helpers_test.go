// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/later"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

var (
	addrA = classic.Addr{0x01, 0x00, 0x00, 0x43, 0xCC, 0x28}
	addrB = classic.Addr{0x66, 0x55, 0x44, 0x33, 0x22, 0x11}
)

type peer struct {
	h *hcihost.Host
	m *l2cap.Mux
	a *Agent
}

// newPeer brings up a host on air. mk, if set, puts an agent on its mux.
func newPeer(t *testing.T, air *sim.Air, addr classic.Addr, mk func(*l2cap.Mux) *Agent) *peer {
	t.Helper()
	p := &peer{}
	p.h = simhost.New(t, air.Controller(addr), classic.MemKeys{}, func(h *hcihost.Host) {
		p.m = l2cap.New(h)
		if mk != nil {
			p.a = mk(p.m)
		}
		h.Discoverable = true
	})
	t.Cleanup(drainLater)
	return p
}

// drainLater waits for callbacks queued so far, such as a media channel's
// Close, so they finish before the hosts stop.
func drainLater() {
	done := make(chan struct{})
	later.Run(func() { close(done) })
	<-done
}

// connect makes an ACL link from p to q and returns p's side of it.
func (p *peer) connect(t *testing.T, q *peer) *l2cap.Link {
	t.Helper()
	c, err := p.h.Connect(q.h.Addr())
	if err != nil {
		t.Fatal(err)
	}
	l := p.m.Link(c)
	if l == nil {
		t.Fatal("no link")
	}
	return l
}

func sbcCaps(delay bool) Caps {
	return Caps{Codec: CodecSBC, SBC: AllSBC, DelayReporting: delay}
}

func aacCaps() Caps {
	return Caps{Codec: CodecAAC, AAC: &AAC{
		ObjectTypes: AACMPEG2LC | AACMPEG4LC,
		Freqs:       AACFreq44100 | AACFreq48000,
		Channels:    AACMono | AACStereo,
		VBR:         true,
		Bitrate:     320000,
	}}
}

func recv[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out")
	}
	var v T
	return v
}

func waitDone(t *testing.T, c <-chan struct{}) {
	t.Helper()
	select {
	case <-c:
	case <-time.After(2 * time.Second):
		t.Fatal("not done")
	}
}

// eventually polls f for up to 2 seconds.
func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal(what)
}
