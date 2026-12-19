package wait

import (
	"runtime"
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

func TestCalls(t *testing.T) {
	var c Calls
	x := c.Add(3)
	if c.At(3) != x || c.At(4) != nil {
		t.Fatal("At")
	}
	x.C <- []byte{1}
	if c.Take(3) != x || c.At(3) != nil {
		t.Fatal("Take")
	}
	c.Put(x)
	if y := c.Add(5); y != x || len(y.C) != 0 {
		t.Fatal("Put did not drain, or Add did not reuse")
	}
	n := testing.AllocsPerRun(50, func() {
		c.Put(c.Take(5))
		c.Add(5)
	})
	if n != 0 {
		t.Fatalf("%v allocations per request", n)
	}
}

// A running timer starts again without allocating, also after a collection.
func TestTimerRestartAllocs(t *testing.T) {
	var w Timer
	w.Start(time.Hour)
	n := testing.AllocsPerRun(20, func() {
		runtime.GC()
		w.Start(time.Hour)
	})
	w.Stop()
	if n != 0 {
		t.Fatalf("%v allocations per start", n)
	}
}
