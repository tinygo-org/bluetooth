package l2cap

import (
	"testing"
	"time"
)

// Read takes a waiting packet, and waits out a timeout, without allocating.
func TestReadAllocs(t *testing.T) {
	ch := &Channel{in: make(chan []byte, 1), closed: make(chan struct{})}
	p := []byte{1, 2, 3}
	ch.Read(time.Microsecond)
	n := testing.AllocsPerRun(50, func() {
		ch.in <- p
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
	l := &Link{rx: make(chan []byte, 4), rxRing: rxRing{slots: make([][]byte, 8)}}
	for i := range l.slots {
		l.slots[i] = make([]byte, 0, 64)
	}
	pdu := make([]byte, 40)
	n := testing.AllocsPerRun(50, func() {
		l.data(pdu)
		<-l.rx
	})
	if n != 0 {
		t.Errorf("%v allocations per packet", n)
	}
}

// A closed link's ring goes to the next link, at the same position.
func TestRingReuse(t *testing.T) {
	m := &Mux{MTU: 60, RxSlots: 4}
	r := m.takeRing()
	r.slot = 3
	first := &r.slots[0][:1][0]
	m.spare = append(m.spare, r)
	r2 := m.takeRing()
	if &r2.slots[0][:1][0] != first || r2.slot != 3 {
		t.Fatal("ring not reused")
	}
	if len(m.spare) != 0 {
		t.Fatal("ring still spare")
	}
	m.MTU = 100
	m.spare = append(m.spare, r2)
	if r3 := m.takeRing(); cap(r3.slots[0]) != 104 {
		t.Fatal("ring of the old MTU reused")
	}
}
