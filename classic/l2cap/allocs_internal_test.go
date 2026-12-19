package l2cap

import (
	"testing"
	"time"
)

// Read takes a waiting packet, and waits out a timeout, without allocating.
func TestReadAllocs(t *testing.T) {
	ch := &Channel{in: make(chan pkt, 1), closed: make(chan struct{})}
	r := newRing(2, 8)
	ch.Read(time.Microsecond)
	n := testing.AllocsPerRun(50, func() {
		ch.in <- must(r.take([]byte{1, 2, 3}))
		if _, err := ch.Read(time.Second); err != nil {
			t.Fatal(err)
		}
	})
	if n != 0 {
		t.Errorf("%v allocations to read a waiting packet", n)
	}
	n = testing.AllocsPerRun(20, func() {
		if _, err := ch.Read(time.Microsecond); err != errTimeout {
			t.Fatal(err)
		}
	})
	if n != 0 {
		t.Errorf("%v allocations to time out", n)
	}
}

// With slots, a packet is copied into a slot, not a new buffer.
func TestDataAllocs(t *testing.T) {
	l := &Link{rx: make(chan pkt, 4), ring: newRing(8, 64)}
	pdu := make([]byte, 40)
	n := testing.AllocsPerRun(50, func() {
		l.data(pdu)
		p := <-l.rx
		p.put()
	})
	if n != 0 {
		t.Errorf("%v allocations per packet", n)
	}
}

// A closed link's ring goes to the next link with every slot free.
func TestRingReuse(t *testing.T) {
	m := &Mux{MTU: 60, RxSlots: 4}
	r := m.takeRing()
	old := must(r.take([]byte{1}))
	m.spare = append(m.spare, r)
	if r2 := m.takeRing(); r2 != r || len(r2.free) != 4 {
		t.Fatal("ring not reused with all slots free")
	}
	old.put() // from the old link: must not free a slot twice
	if len(r.free) != 4 {
		t.Fatalf("%d free slots", len(r.free))
	}
	m.MTU = 100
	m.spare = append(m.spare, r)
	if r3 := m.takeRing(); cap(r3.bufs[0]) != 104 {
		t.Fatal("ring of the old MTU reused")
	}
}
