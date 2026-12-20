// SPDX-License-Identifier: BSD-3-Clause

package sdp

import (
	"testing"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

// link connects two hosts and gives the first one's link and the second one's mux.
func link(t *testing.T) (*l2cap.Link, *l2cap.Mux) {
	air := sim.NewAir()
	var pm, sm *l2cap.Mux
	pico := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 6}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = l2cap.New(h)
	})
	spk := simhost.New(t, air.Controller(classic.Addr{6, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		sm = l2cap.New(h)
		h.Discoverable = true
	})
	c, err := pico.Connect(spk.Addr())
	if err != nil {
		t.Fatal(err)
	}
	return pm.Link(c), sm
}

// fake answers each request with rsp. A nil answer closes the channel.
func fake(m *l2cap.Mux, rsp func(req []byte) []byte) {
	m.Listen(l2cap.PSMSDP, func(ch *l2cap.Channel) {
		for {
			req, err := ch.Read(0)
			if err != nil {
				return
			}
			b := rsp(req)
			if b == nil {
				ch.Close()
				return
			}
			if ch.Send(b) != nil {
				return
			}
		}
	})
}

// reply is an answer to req with params p.
func reply(req []byte, pdu byte, p ...byte) []byte {
	return append([]byte{pdu, req[1], req[2], byte(len(p) >> 8), byte(len(p))}, p...)
}

func TestFindNoServer(t *testing.T) {
	l, _ := link(t)
	if _, err := Find(l, UUIDAudioSink); err == nil {
		t.Fatal("found records without an SDP server")
	}
}

func TestFindBadAnswers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer func(req []byte) []byte
	}{
		{"closed", func([]byte) []byte { return nil }},
		{"short", func(req []byte) []byte { return req[:4] }},
		{"transaction", func(req []byte) []byte { return []byte{pduSearchAttrRsp, 9, 9, 0, 3, 0, 0, 0} }},
		{"error", func(req []byte) []byte { return reply(req, pduError, 0, 3) }},
		{"pdu", func(req []byte) []byte { return reply(req, pduSearchRsp, 0, 0, 0) }},
		{"no params", func(req []byte) []byte { return reply(req, pduSearchAttrRsp, 0) }},
		{"list length", func(req []byte) []byte { return reply(req, pduSearchAttrRsp, 0, 9, 0) }},
		{"state length", func(req []byte) []byte { return reply(req, pduSearchAttrRsp, 0, 0, 5) }},
		{"never ends", func(req []byte) []byte { return reply(req, pduSearchAttrRsp, 0, 1, 0x35, 2, 0, 1) }},
		{"bad list", func(req []byte) []byte { return reply(req, pduSearchAttrRsp, 0, 1, 0x35, 0) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, sm := link(t)
			fake(sm, tc.answer)
			if recs, err := Find(l, UUIDAudioSink); err == nil {
				t.Fatalf("no error, %d records", len(recs))
			}
		})
	}
}

// Attributes after a bad ID or value are dropped.
func TestFindBadRecords(t *testing.T) {
	l, sm := link(t)
	lists := Seq(
		Seq(Uint16(AttrHandle), Uint32(1), []byte{0x25}),
		Seq(Uint16(AttrHandle), Uint32(2), Uint16(AttrClasses), []byte{0x25, 9}),
	)
	fake(sm, func(req []byte) []byte {
		p := append([]byte{byte(len(lists) >> 8), byte(len(lists))}, lists...)
		return reply(req, pduSearchAttrRsp, append(p, 0)...)
	})
	recs, err := Find(l, UUIDAudioSink)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || len(recs[0]) != 1 || len(recs[1]) != 1 {
		t.Fatalf("records %v", recs)
	}
}
