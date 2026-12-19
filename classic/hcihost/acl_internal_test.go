// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import "testing"

// An L2CAP packet longer than MaxRx is dropped with its continuations, and
// not reassembled in a buffer that grows to its length. One that fits is
// still delivered.
func TestACLTooBigDropped(t *testing.T) {
	var got [][]byte
	c := &Conn{Handle: 1, MaxRx: 4 + 100, Data: func(p []byte) { got = append(got, append([]byte(nil), p...)) }}
	h := &Host{conns: map[uint16]*Conn{1: c}}
	h.acl(1, true, []byte{0xFF, 0xFF, 0x40, 0x00, 1, 2, 3}) // 65535 bytes
	for i := 0; i < 10; i++ {
		h.acl(1, false, make([]byte, 50))
	}
	if len(got) != 0 || cap(c.rx) > 200 {
		t.Fatalf("delivered %d, buffer grew to %d", len(got), cap(c.rx))
	}
	h.acl(1, true, []byte{6, 0, 0x40, 0x00, 1, 2, 3})
	h.acl(1, false, []byte{4, 5, 6})
	if len(got) != 1 || len(got[0]) != 10 {
		t.Fatalf("a packet that fits: %v", got)
	}
}
