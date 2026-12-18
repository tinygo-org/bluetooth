// SPDX-License-Identifier: BSD-3-Clause

package later

import (
	"sync"
	"testing"
)

func TestOrder(t *testing.T) {
	var mu sync.Mutex
	var got []int
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		Run(func() {
			mu.Lock()
			got = append(got, i)
			mu.Unlock()
			if i%10 == 0 {
				// A callback may queue another.
				wg.Add(1)
				Run(func() { wg.Done() })
			}
			wg.Done()
		})
	}
	wg.Wait()
	for i, v := range got {
		if v != i {
			t.Fatalf("ran %v", got)
		}
	}
}
