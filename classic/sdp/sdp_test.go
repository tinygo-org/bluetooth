// SPDX-License-Identifier: BSD-3-Clause

package sdp

import (
	"bytes"
	"testing"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

func TestFindSink(t *testing.T) {
	air := sim.NewAir()
	var pm, sm *l2cap.Mux
	pico := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 6}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = l2cap.New(h)
	})
	spk := simhost.New(t, air.Controller(classic.Addr{6, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		sm = l2cap.New(h)
		h.Discoverable = true
	})
	Serve(sm, Record{AttrHandle: Uint32(0x10000), AttrClasses: Seq(UUID16(0x1112))}, A2DP(0x10001, true, "Speaker"))
	c, err := pico.Connect(spk.Addr())
	if err != nil {
		t.Fatal(err)
	}
	recs, err := Find(pm.Link(c), UUIDAudioSink)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	r := recs[0]
	if psm, ok := r.Protocol(UUIDL2CAP); !ok || psm != l2cap.PSMAVDTP {
		t.Fatalf("PSM %#x %v", psm, ok)
	}
	if v, ok := r.Protocol(UUIDAVDTP); !ok || v != 0x0103 {
		t.Fatalf("AVDTP version %#x", v)
	}
	if r.Profile(UUIDA2DP) != 0x0103 || r.Features() != 2 {
		t.Fatalf("profile %#x features %#x", r.Profile(UUIDA2DP), r.Features())
	}
	if recs, err := Find(pm.Link(c), UUIDAudioSource); err != nil || len(recs) != 0 {
		t.Fatalf("source: %d, %v", len(recs), err)
	}
}

// A small byte limit makes the answer come in parts.
func TestContinuation(t *testing.T) {
	recs := []Record{A2DP(0x10001, true, "A speaker with a long name, to be cut in parts")}
	params := append(Seq(UUID16(UUIDAudioSink)), 0x00, 0x10)
	params = append(params, Seq(Uint32(0x0000FFFF))...)
	var got []byte
	cont := []byte{0}
	for i := 0; i < 50; i++ {
		p := append(append([]byte(nil), params...), cont...)
		req := append([]byte{pduSearchAttrReq, 0, byte(i), byte(len(p) >> 8), byte(len(p))}, p...)
		rsp := answer(recs, req, 672)
		if rsp[0] != pduSearchAttrRsp {
			t.Fatalf("answer %x", rsp)
		}
		b := rsp[5:]
		n := int(be16(b))
		if n > 16 {
			t.Fatalf("part of %d bytes", n)
		}
		got = append(got, b[2:2+n]...)
		cont = b[2+n:]
		if cont[0] == 0 {
			break
		}
	}
	want := Seq(recs[0].encode([]uint32{0xFFFF}))
	if !bytes.Equal(got, want) {
		t.Fatalf("parts don't add up")
	}
}

// The encoding, byte by byte, of a sink's protocol list.
func TestEncoding(t *testing.T) {
	got := A2DP(1, true, "x")[AttrProtocols]
	want := []byte{0x35, 0x10, 0x35, 0x06, 0x19, 0x01, 0x00, 0x09, 0x00, 0x19, 0x35, 0x06, 0x19, 0x00, 0x19, 0x09, 0x01, 0x03}
	if !bytes.Equal(got, want) {
		t.Fatalf("%x", got)
	}
}

func TestHugeLength(t *testing.T) {
	if _, _, err := Parse([]byte{0x37, 0xFF, 0xFF, 0xFF, 0xFF}); err == nil {
		t.Fatal("parsed a 4 GB element")
	}
	p := []byte{0x37, 0xFF, 0xFF, 0xFF, 0xFF, 0x00, 0x10, 0x00}
	req := append([]byte{pduSearchAttrReq, 0, 1, 0, byte(len(p))}, p...)
	if rsp := answer(nil, req, 672); rsp[0] != pduError {
		t.Fatalf("answer %x", rsp)
	}
}

func TestTinyMTU(t *testing.T) {
	recs := []Record{A2DP(0x10001, true, "x")}
	p := append(Seq(UUID16(UUIDAudioSink)), 0xFF, 0xFF)
	p = append(p, Seq(Uint32(0x0000FFFF))...)
	p = append(p, 0)
	req := append([]byte{pduSearchAttrReq, 0, 1, 0, byte(len(p))}, p...)
	if rsp := answer(recs, req, 8); rsp[0] != pduSearchAttrRsp {
		t.Fatalf("answer %x", rsp)
	}
}
