package l2cap

import "testing"

// A packet arriving on a full queue is dropped before it takes a slot.
func TestFullQueueDropsBeforeCopying(t *testing.T) {
	l := &Link{rx: make(chan []byte, 2), rxRing: rxRing{slots: make([][]byte, 3)}}
	for i := range l.slots {
		l.slots[i] = make([]byte, 0, 8)
	}
	l.data([]byte{1, 1, 1})
	l.data([]byte{2, 2, 2})
	first := <-l.rx // the reader has it
	l.data([]byte{3, 3, 3})
	l.data([]byte{4, 4, 4}) // queue full: dropped
	if l.Dropped != 1 {
		t.Fatalf("dropped %d, want 1", l.Dropped)
	}
	if first[0] != 1 {
		t.Fatalf("the packet being read was overwritten: %v", first)
	}
}
