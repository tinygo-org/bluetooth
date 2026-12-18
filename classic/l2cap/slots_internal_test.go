package l2cap

import (
	"bytes"
	"testing"
	"time"
)

// A packet arriving on a full queue is dropped, and frees its slot.
func TestFullQueueDrops(t *testing.T) {
	l := &Link{rx: make(chan pkt, 2), ring: newRing(3, 8)}
	l.data([]byte{1, 1, 1})
	l.data([]byte{2, 2, 2})
	first := <-l.rx // the reader has it
	l.data([]byte{3, 3, 3})
	l.data([]byte{4, 4, 4}) // queue full: dropped
	if l.Dropped != 1 {
		t.Fatalf("dropped %d, want 1", l.Dropped)
	}
	if first.b[0] != 1 {
		t.Fatalf("the packet being read was overwritten: %v", first.b)
	}
}

// A packet from Read keeps its bytes while other channels are busy, until the
// next Read. Slots in use are not taken; packets get their own buffer then.
func TestHeldPacket(t *testing.T) {
	r := newRing(2, 16)
	a := &Channel{in: make(chan pkt, 4), closed: make(chan struct{})}
	b := &Channel{in: make(chan pkt, 4), closed: make(chan struct{})}
	a.deliver(r.take([]byte("held")))
	p, err := a.Read(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		b.deliver(r.take(bytes.Repeat([]byte{byte(i)}, 4)))
	}
	for i := 0; i < 4; i++ {
		q, err := b.Read(time.Second)
		if err != nil || q[0] != byte(i) {
			t.Fatalf("packet %d: %v %v", i, q, err)
		}
		b.deliver(r.take([]byte("over")))
	}
	if string(p) != "held" {
		t.Fatalf("held packet changed to %q", p)
	}
	a.Read(time.Microsecond)
	if len(r.free) != 1 {
		t.Fatalf("%d free slots after the next Read, want 1", len(r.free))
	}
}

// Closing a channel frees its queued and held slots.
func TestShutFrees(t *testing.T) {
	r := newRing(3, 8)
	ch := &Channel{in: make(chan pkt, 4), closed: make(chan struct{})}
	ch.deliver(r.take([]byte{1}))
	ch.deliver(r.take([]byte{2}))
	ch.deliver(r.take([]byte{3}))
	if _, err := ch.Read(time.Second); err != nil {
		t.Fatal(err)
	}
	ch.shut(ErrClosed)
	if len(r.free) != 3 {
		t.Fatalf("%d free slots after close, want 3", len(r.free))
	}
}
