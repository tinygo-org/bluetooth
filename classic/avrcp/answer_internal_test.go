// SPDX-License-Identifier: BSD-3-Clause

package avrcp

import "testing"

// The answer goes to the request in the call's own buffer, since the reader
// reuses its receive buffer at the next Read.
func TestAnswerCopied(t *testing.T) {
	s := &Session{watchLabel: -1}
	c := s.calls.Add(3)
	frame := []byte{rsAccepted, 0x48, opVendor, 1, 2, 3}
	s.response(3, frame)
	frame[3] = 0xFF // the receive buffer is used again
	if got := <-c.C; got[3] != 1 {
		t.Fatalf("answer changed with the receive buffer: %v", got)
	}
}
