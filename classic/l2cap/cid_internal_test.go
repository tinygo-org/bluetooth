// SPDX-License-Identifier: BSD-3-Clause

package l2cap

import "testing"

// Local CIDs wrap to 0x0040, not into the fixed CIDs.
func TestCIDWrap(t *testing.T) {
	l := &Link{m: &Mux{}, chans: map[uint16]*Channel{}, next: 0xFFFE}
	l.chans[cidFirst] = &Channel{}
	var got []uint16
	for i := 0; i < 3; i++ {
		got = append(got, l.newChannel(1).local)
	}
	if got[0] != 0xFFFE || got[1] != 0xFFFF || got[2] != cidFirst+1 {
		t.Fatalf("CIDs %#x", got)
	}
}
