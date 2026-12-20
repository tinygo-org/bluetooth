// SPDX-License-Identifier: BSD-3-Clause

package sdp

import (
	"bytes"
	"strings"
	"testing"
)

func req(pdu byte, params ...[]byte) []byte {
	var p []byte
	for _, x := range params {
		p = append(p, x...)
	}
	return append([]byte{pdu, 0x12, 0x34, byte(len(p) >> 8), byte(len(p))}, p...)
}

func errCode(t *testing.T, rsp []byte) uint16 {
	t.Helper()
	if len(rsp) != 7 || rsp[0] != pduError {
		t.Fatalf("not an error: %x", rsp)
	}
	return be16(rsp[5:])
}

func TestTextAndLongSeq(t *testing.T) {
	if b := Text(strings.Repeat("x", 300)); b[1] != 255 || len(b) != 257 {
		t.Fatalf("text of %d bytes, length %d", len(b), b[1])
	}
	b := Seq(Text(strings.Repeat("x", 200)), Text(strings.Repeat("y", 200)))
	if b[0] != 0x36 || int(be16(b[1:])) != 404 || len(b) != 407 {
		t.Fatalf("header %x, %d bytes", b[:3], len(b))
	}
	e, rest, err := Parse(b)
	if err != nil || len(rest) != 0 || len(e.Items()) != 2 {
		t.Fatalf("%v %d items", err, len(e.Items()))
	}
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in   []byte
		typ  byte
		data []byte
	}{
		{[]byte{0x00}, TypeNil, []byte{}},
		{[]byte{0x25, 2, 'h', 'i'}, TypeText, []byte("hi")},
		{[]byte{0x26, 0, 2, 'h', 'i'}, TypeText, []byte("hi")},
		{[]byte{0x27, 0, 0, 0, 2, 'h', 'i'}, TypeText, []byte("hi")},
		{[]byte{0x1A, 0, 0, 0x11, 0x0B}, TypeUUID, []byte{0, 0, 0x11, 0x0B}},
	} {
		e, _, err := Parse(tc.in)
		if err != nil || e.Type != tc.typ || !bytes.Equal(e.Data, tc.data) {
			t.Errorf("%x: %+v %v", tc.in, e, err)
		}
	}
	for _, in := range [][]byte{nil, {0x25}, {0x26, 0}, {0x27, 0, 0, 0}, {0x0A, 1, 2}} {
		if _, _, err := Parse(in); err == nil {
			t.Errorf("%x parsed", in)
		}
	}
}

func TestUUIDSizes(t *testing.T) {
	long := []byte{0x1C, 0, 0, 0x11, 0x0B, 0, 0, 0x10, 0, 0x80, 0, 0, 0x80, 0x5F, 0x9B, 0x34, 0xFB}
	for _, b := range [][]byte{UUID16(0x110B), {0x1A, 0, 0, 0x11, 0x0B}, long} {
		e, _, err := Parse(b)
		if err != nil || e.UUID16() != 0x110B {
			t.Errorf("%x: %#x %v", b, e.UUID16(), err)
		}
	}
	if u := (Elem{Type: TypeUUID, Data: []byte{1}}).UUID16(); u != 0 {
		t.Errorf("1-byte UUID gave %#x", u)
	}
}

// A bad element ends a sequence's items.
func TestItemsStopAtBadElement(t *testing.T) {
	e := Elem{Type: TypeSeq, Data: append(UUID16(1), 0x25, 9)}
	if n := len(e.Items()); n != 1 {
		t.Fatalf("%d items", n)
	}
}

func TestRecordLookups(t *testing.T) {
	r := Record{AttrClasses: []byte{0x25}}
	if _, ok := r.Attr(AttrClasses); ok {
		t.Error("bad attribute decoded")
	}
	if r.Profile(UUIDA2DP) != 0 || r.Features() != 0 {
		t.Error("profile or features without the attribute")
	}
	if _, ok := r.Protocol(UUIDL2CAP); ok {
		t.Error("protocol without the attribute")
	}
	r = A2DP(1, false, "src")
	if r.Profile(UUIDRemote) != 0 {
		t.Error("profile not in the record")
	}
	if _, ok := r.Protocol(UUIDAVCTP); ok {
		t.Error("protocol not in the record")
	}
	if r.Features() != 1 {
		t.Errorf("source features %#x", r.Features())
	}
	r[AttrProtocols] = Seq(Seq(UUID16(UUIDL2CAP)))
	if v, ok := r.Protocol(UUIDL2CAP); !ok || v != 0 {
		t.Errorf("protocol without parameter: %#x %v", v, ok)
	}
}

func TestAVRCPRecords(t *testing.T) {
	tg := AVRCP(2, true, AVRCPMonitor, "tg")
	ct := AVRCP(3, false, AVRCPPlayer, "ct")
	if !tg.has([]uint16{UUIDRemoteTG}) || tg.has([]uint16{UUIDRemoteCT}) {
		t.Error("target classes")
	}
	if !ct.has([]uint16{UUIDRemote, UUIDRemoteCT}) || ct.has([]uint16{UUIDRemoteTG}) {
		t.Error("controller classes")
	}
	for _, r := range []Record{tg, ct} {
		if v, ok := r.Protocol(UUIDL2CAP); !ok || v != 0x0017 {
			t.Errorf("PSM %#x", v)
		}
		if v, ok := r.Protocol(UUIDAVCTP); !ok || v != 0x0104 {
			t.Errorf("AVCTP version %#x", v)
		}
		if r.Profile(UUIDRemote) != 0x0106 {
			t.Errorf("AVRCP version %#x", r.Profile(UUIDRemote))
		}
	}
	if tg.Features() != AVRCPMonitor || ct.Features() != AVRCPPlayer {
		t.Errorf("features %#x %#x", tg.Features(), ct.Features())
	}
}

func TestContainsUUIDBadData(t *testing.T) {
	if containsUUID([]byte{0x25}, 1) {
		t.Error("found a UUID in a bad element")
	}
	if containsUUID([]byte{0x35, 2, 0x25, 9}, 1) {
		t.Error("found a UUID in a bad sequence")
	}
	if !containsUUID([]byte{0x3D, 3, 0x19, 0, 1}, 1) {
		t.Error("no UUID found in an alternative")
	}
}

var allAttrs = Seq(Uint32(0x0000FFFF))

func TestAnswerErrors(t *testing.T) {
	recs := []Record{A2DP(0x10001, true, "x")}
	if rsp := answer(recs, []byte{pduSearchReq, 0, 1, 0}, 672); rsp != nil {
		t.Errorf("short request answered %x", rsp)
	}
	bad := req(pduSearchReq, Seq(UUID16(1)), []byte{0, 1, 0})
	bad[4]++
	for _, tc := range []struct {
		name string
		req  []byte
		code uint16
	}{
		{"size", bad, 0x0004},
		{"pattern", req(pduSearchReq, UUID16(1), []byte{0, 1, 0}), 0x0003},
		{"bad pattern", req(pduSearchAttrReq, []byte{0x35}), 0x0003},
		{"handle", req(pduAttrReq, []byte{0, 1}), 0x0003},
		{"pdu", req(0x20, Seq(UUID16(1))), 0x0003},
		{"count", req(pduSearchReq, Seq(UUID16(1)), []byte{0}), 0x0003},
		{"search state", req(pduSearchReq, Seq(UUID16(1)), []byte{0, 1}), 0x0003},
		{"ids", req(pduSearchAttrReq, Seq(UUID16(UUIDAudioSink)), []byte{0, 0x40}, UUID16(1), []byte{0}), 0x0003},
		{"ids state", req(pduSearchAttrReq, Seq(UUID16(UUIDAudioSink)), []byte{0, 0x40}, allAttrs), 0x0003},
		{"record", req(pduAttrReq, Uint32(7)[1:], []byte{0, 0x40}, allAttrs, []byte{0}), 0x0002},
		{"state", req(pduAttrReq, Uint32(0x10001)[1:], []byte{0, 0x40}, allAttrs, []byte{2, 0xFF, 0xFF}), 0x0005},
	} {
		rsp := answer(recs, tc.req, 672)
		if len(rsp) < 3 || rsp[1] != tc.req[1] || rsp[2] != tc.req[2] {
			t.Errorf("%s: answer %x", tc.name, rsp)
			continue
		}
		if c := errCode(t, rsp); c != tc.code {
			t.Errorf("%s: code %#x, want %#x", tc.name, c, tc.code)
		}
	}
}

// Service search gives the handles of the records that match
// (Core v5.4 Vol 3 Part B section 4.5).
func TestServiceSearch(t *testing.T) {
	recs := []Record{A2DP(0x10001, true, "a"), AVRCP(0x10002, true, AVRCPMonitor, "b"), A2DP(0x10003, true, "c")}
	rsp := answer(recs, req(pduSearchReq, Seq(UUID16(UUIDAudioSink)), []byte{0, 1}, []byte{0}), 672)
	want := []byte{pduSearchRsp, 0x12, 0x34, 0, 9, 0, 1, 0, 1, 0, 1, 0, 1, 0}
	if !bytes.Equal(rsp, want) {
		t.Fatalf("answer %x", rsp)
	}
	rsp = answer(recs, req(pduSearchReq, Seq(UUID16(UUIDL2CAP)), []byte{0, 9}, []byte{0}), 672)
	if rsp[0] != pduSearchRsp || be16(rsp[5:]) != 3 {
		t.Fatalf("answer %x", rsp)
	}
}

// Service attribute gives one record's attributes by ID and by range
// (Core v5.4 Vol 3 Part B section 4.6).
func TestServiceAttribute(t *testing.T) {
	recs := []Record{A2DP(0x10001, true, "a"), A2DP(0x10002, false, "b")}
	ids := Seq(Uint16(AttrSupportedFeatures), Uint32(0x00000001))
	rsp := answer(recs, req(pduAttrReq, Uint32(0x10002)[1:], []byte{0, 0x40}, ids, []byte{0}), 672)
	if rsp[0] != pduAttrRsp {
		t.Fatalf("answer %x", rsp)
	}
	n := int(be16(rsp[5:]))
	list, _, err := Parse(rsp[7 : 7+n])
	if err != nil {
		t.Fatal(err)
	}
	want := Seq(Uint16(AttrHandle), Uint32(0x10002), Uint16(AttrClasses), Seq(UUID16(UUIDAudioSource)), Uint16(AttrSupportedFeatures), Uint16(1))
	if !bytes.Equal(rsp[7:7+n], want) || list.Type != TypeSeq {
		t.Fatalf("attributes %x", rsp[7:7+n])
	}
	if rsp[7+n] != 0 {
		t.Fatalf("continuation %x", rsp[7+n:])
	}
}
