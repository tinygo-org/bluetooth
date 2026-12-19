// Package wait has a timer that can be used again, so that a wait with a
// timeout does not allocate. TinyGo allocates each new time.Timer.
package wait

import "time"

// Timer is a timer for one waiter at a time. The zero value is ready to use.
type Timer struct {
	t *time.Timer
}

// Start starts the timer for d and returns its channel; nil for d <= 0. A
// running timer starts again, dropping a fire nobody received.
func (w *Timer) Start(d time.Duration) <-chan time.Time {
	if d <= 0 {
		return nil
	}
	if w.t == nil {
		w.t = time.NewTimer(d)
	} else {
		w.t.Reset(d)
	}
	return w.t.C
}

// Stop stops the timer, so that Start can use it again.
func (w *Timer) Stop() {
	if w.t != nil && !w.t.Stop() {
		select {
		case <-w.t.C:
		default:
		}
	}
}
