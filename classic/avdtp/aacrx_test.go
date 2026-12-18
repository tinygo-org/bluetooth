// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"bytes"
	"testing"
)

type pkt struct {
	seq  uint16
	ts   uint32
	mark bool
	data string
}

func reassemble(r *aacRx, pkts []pkt) []string {
	var out []string
	for _, p := range pkts {
		if m, ok := r.waiting(); ok {
			out = append(out, string(m.Frames))
		}
		if m, ok := r.add(p.seq, p.ts, p.mark, []byte(p.data)); ok {
			out = append(out, string(m.Frames))
		}
	}
	if m, ok := r.waiting(); ok {
		out = append(out, string(m.Frames))
	}
	return out
}

func TestAACReassembly(t *testing.T) {
	for _, tc := range []struct {
		name string
		pkts []pkt
		want []string
	}{
		{"marker", []pkt{{1, 10, false, "ab"}, {2, 10, true, "c"}, {3, 20, true, "d"}}, []string{"abc", "d"}},
		{"no marker", []pkt{{1, 10, false, "ab"}, {2, 10, false, "c"}, {3, 20, false, "d"}, {4, 30, false, "e"}}, []string{"abc", "d"}},
		{"marker after none", []pkt{{1, 10, false, "a"}, {2, 20, true, "b"}, {3, 30, true, "c"}}, []string{"a", "b", "c"}},
		{"lost", []pkt{{1, 10, false, "a"}, {3, 10, false, "c"}, {4, 10, true, "d"}, {5, 20, true, "e"}}, []string{"e"}},
		{"lost no marker", []pkt{{1, 10, false, "a"}, {3, 10, false, "c"}, {4, 20, false, "d"}, {5, 30, false, "e"}}, []string{"d"}},
	} {
		got := reassemble(&aacRx{}, tc.pkts)
		if len(got) != len(tc.want) {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
			}
		}
	}
}

func TestAACTooBig(t *testing.T) {
	var r aacRx
	big := string(bytes.Repeat([]byte{1}, 1000))
	var pkts []pkt
	for i := uint16(1); i <= 100; i++ {
		pkts = append(pkts, pkt{i, 10, false, big})
	}
	pkts = append(pkts, pkt{101, 20, true, "x"})
	got := reassemble(&r, pkts)
	if len(got) != 1 || got[0] != "x" {
		t.Fatalf("got %d frames", len(got))
	}
	if cap(r.buf) > 2*maxAACFrame {
		t.Fatalf("buffer grew to %d", cap(r.buf))
	}
}
