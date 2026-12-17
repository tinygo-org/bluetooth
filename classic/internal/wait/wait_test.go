package wait

import (
	"testing"
	"time"
)

func TestTimer(t *testing.T) {
	var w Timer
	if w.Start(0) != nil {
		t.Fatal("Start(0) is not nil")
	}
	select {
	case <-w.Start(time.Millisecond):
	case <-time.After(time.Second):
		t.Fatal("no fire")
	}
	w.Stop()

	// A stopped timer does not fire, and a fired one does not fire again.
	c := w.Start(time.Hour)
	w.Stop()
	select {
	case <-c:
		t.Fatal("fired after Stop")
	case <-time.After(10 * time.Millisecond):
	}
	c = w.Start(time.Millisecond)
	time.Sleep(10 * time.Millisecond)
	w.Stop()
	select {
	case <-w.Start(time.Hour):
		t.Fatal("a stale fire")
	case <-time.After(10 * time.Millisecond):
	}
	w.Stop()
}

func TestTimerAllocs(t *testing.T) {
	var w Timer
	w.Start(time.Hour)
	w.Stop()
	n := testing.AllocsPerRun(100, func() {
		w.Start(time.Hour)
		w.Stop()
	})
	if n != 0 {
		t.Fatalf("%v allocations per use", n)
	}
}
