// SPDX-License-Identifier: BSD-3-Clause

package l2cap

import "sync"

// rxRing holds a link's receive buffers (Mux.RxSlots). A slot is free again
// after the next Read on its channel, or when the channel closes.
type rxRing struct {
	mu   sync.Mutex
	gen  uint32 // a new link starts a new generation, and frees every slot
	bufs [][]byte
	free []int16
}

// pkt is a received packet. slot is its buffer's index plus 1 (0: its own buffer).
type pkt struct {
	b    []byte
	r    *rxRing
	slot int16
	gen  uint32
}

func newRing(n, size int) *rxRing {
	r := &rxRing{bufs: make([][]byte, n), free: make([]int16, 0, n)}
	for i := range r.bufs {
		r.bufs[i] = make([]byte, 0, size)
	}
	r.reset()
	return r
}

func (r *rxRing) reset() {
	r.mu.Lock()
	r.gen++
	r.free = r.free[:0]
	for i := len(r.bufs) - 1; i >= 0; i-- {
		r.free = append(r.free, int16(i))
	}
	r.mu.Unlock()
}

// rxSmall is the largest packet that gets its own buffer when no slot is free.
// Signaling and remote control packets are this small, media packets are not.
const rxSmall = 128

// take copies pdu into a free slot. With no slot free, a packet of up to
// rxSmall bytes goes into a new buffer, and a bigger one is dropped (ok is
// false): the readers are behind, and a new buffer for each media packet
// until they catch up can take all of a microcontroller's heap.
func (r *rxRing) take(pdu []byte) (p pkt, ok bool) {
	if r != nil && len(pdu) <= cap(r.bufs[0]) {
		r.mu.Lock()
		if n := len(r.free); n > 0 {
			i := r.free[n-1]
			r.free = r.free[:n-1]
			gen := r.gen
			r.mu.Unlock()
			return pkt{b: append(r.bufs[i][:0], pdu...), r: r, slot: i + 1, gen: gen}, true
		}
		r.mu.Unlock()
		if len(pdu) > rxSmall {
			return pkt{}, false
		}
	}
	return pkt{b: append([]byte(nil), pdu...)}, true
}

// put frees p's slot. A slot from an earlier link's generation is free already.
func (p pkt) put() {
	if p.slot == 0 {
		return
	}
	r := p.r
	r.mu.Lock()
	if p.gen == r.gen {
		r.free = append(r.free, p.slot-1)
	}
	r.mu.Unlock()
}
