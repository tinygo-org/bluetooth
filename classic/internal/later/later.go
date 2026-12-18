// SPDX-License-Identifier: BSD-3-Clause

// Package later runs short callbacks one after another on one goroutine. A
// goroutine for each callback takes a stack each, 8 KB on the ESP32, and a
// link that closes starts several at once.
package later

import "sync"

var (
	mu      sync.Mutex
	queue   []func()
	running bool
)

// Run runs f soon on the shared goroutine. f must not wait for another
// callback given to Run.
func Run(f func()) {
	mu.Lock()
	queue = append(queue, f)
	start := !running
	running = true
	mu.Unlock()
	if start {
		go run()
	}
}

func run() {
	for i := 0; ; i++ {
		mu.Lock()
		if i == len(queue) {
			clear(queue)
			queue = queue[:0]
			running = false
			mu.Unlock()
			return
		}
		f := queue[i]
		mu.Unlock()
		f()
	}
}
