package hcihost

import (
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/hci"
)

// A waiter for one event takes it, and goes back to the pool, without
// allocating. A late event does not reach the next user of the waiter.
func TestWaiterAllocs(t *testing.T) {
	h := &Host{}
	a := classic.Addr{1, 2, 3, 4, 5, 6}
	ev := []byte{0, 1, 2, 3, 4, 5, 6, 0}
	copy(ev[1:7], a[:])
	cycle := func() {
		w := h.watch(1, matchAddr(hci.EventRoleChange, 1, 8, a))
		h.deliver(hci.EventRoleChange, ev)
		h.deliver(hci.EventRoleChange, ev) // a second one is dropped
		p, err := h.next(w, time.Second)
		if err != nil || p[0] != hci.EventRoleChange || len(p) != 1+len(ev) {
			t.Fatalf("got %v, %v", p, err)
		}
		h.unwatch(w)
	}
	cycle()
	if n := testing.AllocsPerRun(50, cycle); n != 0 {
		t.Errorf("%v allocations per wait", n)
	}

	w := h.watch(1, matchAddr(hci.EventRoleChange, 1, 8, a))
	if _, err := h.next(w, time.Millisecond); err != errTimeout {
		t.Fatalf("no event: %v", err)
	}
	h.unwatch(w)
	h.deliver(hci.EventRoleChange, ev) // after unwatch: reaches no one
	w = h.watch(1, matchAddr(hci.EventRoleChange, 1, 8, a))
	if _, err := h.next(w, time.Millisecond); err != errTimeout {
		t.Fatalf("a late event reached a new waiter: %v", err)
	}
	h.unwatch(w)
}

func TestMatch(t *testing.T) {
	a := classic.Addr{1, 2, 3, 4, 5, 6}
	ev := make([]byte, 11)
	copy(ev[3:9], a[:])
	ev[1] = 0x42
	m := matchAddr(hci.EventConnComplete, 3, 9, a)
	if !m.ok(hci.EventConnComplete, ev) || m.ok(hci.EventRoleChange, ev) || m.ok(hci.EventConnComplete, ev[:8]) {
		t.Fatal("address match")
	}
	m = matchHandle(hci.EventAuthComplete, 3, 0x42)
	other := matchHandle(hci.EventAuthComplete, 3, 0x43)
	if !m.ok(hci.EventAuthComplete, ev) || other.ok(hci.EventAuthComplete, ev) {
		t.Fatal("handle match")
	}
	m = matchCodes(hci.EventInquiryResult, hci.EventInquiryComplete)
	if !m.ok(hci.EventInquiryComplete, nil) || m.ok(hci.EventConnComplete, nil) {
		t.Fatal("code match")
	}
}
