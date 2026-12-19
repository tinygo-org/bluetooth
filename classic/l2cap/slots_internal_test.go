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
	a.deliver(must(r.take([]byte("held"))))
	p, err := a.Read(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		b.deliver(must(r.take(bytes.Repeat([]byte{byte(i)}, 4))))
	}
	for i := 0; i < 4; i++ {
		q, err := b.Read(time.Second)
		if err != nil || q[0] != byte(i) {
			t.Fatalf("packet %d: %v %v", i, q, err)
		}
		b.deliver(must(r.take([]byte("over"))))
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
	ch.deliver(must(r.take([]byte{1})))
	ch.deliver(must(r.take([]byte{2})))
	ch.deliver(must(r.take([]byte{3})))
	if _, err := ch.Read(time.Second); err != nil {
		t.Fatal(err)
	}
	ch.shut(ErrClosed)
	if len(r.free) != 3 {
		t.Fatalf("%d free slots after close, want 3", len(r.free))
	}
}

func must(p pkt, ok bool) pkt {
	if !ok {
		panic("no receive slot")
	}
	return p
}

// With every slot in use, a small packet (signaling) still gets its own
// buffer, and a bigger one (media) is dropped and counted.
func TestNoSlotDropsBigPackets(t *testing.T) {
	l := &Link{rx: make(chan pkt, 4), ring: newRing(1, 4+300)}
	l.data([]byte{1, 1, 1}) // takes the only slot
	l.data([]byte{2, 2, 2}) // small: its own buffer
	if len(l.rx) != 2 || l.Dropped != 0 || l.NoSlot != 0 {
		t.Fatalf("queued %d, dropped %d, no slot %d", len(l.rx), l.Dropped, l.NoSlot)
	}
	l.data(make([]byte, rxSmall+1)) // media: dropped
	if len(l.rx) != 2 || l.NoSlot != 1 {
		t.Fatalf("queued %d, no slot %d", len(l.rx), l.NoSlot)
	}
	(<-l.rx).put() // the reader is done with the first
	l.data(make([]byte, rxSmall+1))
	if len(l.rx) != 2 || l.NoSlot != 1 {
		t.Fatalf("with a free slot: queued %d, no slot %d", len(l.rx), l.NoSlot)
	}
}

// Read leaves its timer running, and a fire from an earlier Read does not
// end a later one.
func TestReadTimerLeftRunning(t *testing.T) {
	ch := &Channel{in: make(chan pkt, 1), closed: make(chan struct{})}
	r := newRing(2, 8)
	if _, err := ch.Read(time.Millisecond); err != errTimeout {
		t.Fatalf("read with nothing: %v", err)
	}
	go func() {
		time.Sleep(5 * time.Millisecond)
		ch.deliver(must(r.take([]byte{8})))
	}()
	if p, err := ch.Read(10 * time.Millisecond); err != nil || p[0] != 8 {
		t.Fatalf("read %v %v", p, err)
	}
	time.Sleep(30 * time.Millisecond) // the timer fires meanwhile
	go func() {
		time.Sleep(30 * time.Millisecond)
		ch.deliver(must(r.take([]byte{9})))
	}()
	if p, err := ch.Read(time.Second); err != nil || p[0] != 9 {
		t.Fatalf("read after an old fire: %v %v", p, err)
	}
}
