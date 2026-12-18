// SPDX-License-Identifier: BSD-3-Clause

// Package sdp implements as much of SDP as A2DP needs, both client and server.
// SDP is big-endian.
package sdp

import (
	"errors"
	"sort"
	"time"

	"tinygo.org/x/bluetooth/classic/l2cap"
)

// Service class and protocol UUIDs (16-bit).
const (
	UUIDL2CAP       = 0x0100
	UUIDAVDTP       = 0x0019
	UUIDAudioSource = 0x110A
	UUIDAudioSink   = 0x110B
	UUIDA2DP        = 0x110D
	UUIDPublic      = 0x1002 // public browse group
	UUIDAVCTP       = 0x0017
	UUIDRemoteTG    = 0x110C // A/V remote control target
	UUIDRemote      = 0x110E // A/V remote control
	UUIDRemoteCT    = 0x110F // A/V remote control controller
)

// AVRCP categories, in its records' supported features.
const (
	AVRCPPlayer  = 0x0001 // category 1: a player or recorder
	AVRCPMonitor = 0x0002 // category 2: a monitor or amplifier (has a volume)
)

// Attribute IDs.
const (
	AttrHandle            = 0x0000
	AttrClasses           = 0x0001
	AttrProtocols         = 0x0004
	AttrBrowseGroups      = 0x0005
	AttrProfiles          = 0x0009
	AttrServiceName       = 0x0100
	AttrSupportedFeatures = 0x0311
)

// PDU IDs.
const (
	pduError         = 0x01
	pduSearchReq     = 0x02
	pduSearchRsp     = 0x03
	pduAttrReq       = 0x04
	pduAttrRsp       = 0x05
	pduSearchAttrReq = 0x06
	pduSearchAttrRsp = 0x07
)

// Data element types.
const (
	TypeNil  = 0
	TypeUint = 1
	TypeInt  = 2
	TypeUUID = 3
	TypeText = 4
	TypeBool = 5
	TypeSeq  = 6
	TypeAlt  = 7
	TypeURL  = 8
)

func be16(b []byte) uint16 { return uint16(b[0])<<8 | uint16(b[1]) }
func be32(b []byte) uint32 { return uint32(be16(b))<<16 | uint32(be16(b[2:])) }

// Encoding data elements.

func UUID16(v uint16) []byte { return []byte{0x19, byte(v >> 8), byte(v)} }
func Uint16(v uint16) []byte { return []byte{0x09, byte(v >> 8), byte(v)} }
func Uint32(v uint32) []byte {
	return []byte{0x0A, byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}
}

func Text(s string) []byte {
	if len(s) > 255 {
		s = s[:255]
	}
	return append([]byte{0x25, byte(len(s))}, s...)
}

// Seq is a sequence of elements.
func Seq(elems ...[]byte) []byte {
	n := 0
	for _, e := range elems {
		n += len(e)
	}
	var b []byte
	if n < 256 {
		b = append(make([]byte, 0, 2+n), 0x35, byte(n))
	} else {
		b = append(make([]byte, 0, 3+n), 0x36, byte(n>>8), byte(n))
	}
	for _, e := range elems {
		b = append(b, e...)
	}
	return b
}

// Elem is a decoded data element.
type Elem struct {
	Type byte
	Data []byte // the value: number or UUID bytes, text, or a sequence's contents
}

var errBad = errors.New("sdp: malformed data element")

// Parse reads the data element at the start of b.
func Parse(b []byte) (Elem, []byte, error) {
	if len(b) < 1 {
		return Elem{}, nil, errBad
	}
	t, sz := b[0]>>3, b[0]&7
	b = b[1:]
	var n int
	switch {
	case t == TypeNil:
		n = 0
	case sz <= 4:
		n = 1 << sz
	case sz == 5 && len(b) >= 1:
		n, b = int(b[0]), b[1:]
	case sz == 6 && len(b) >= 2:
		n, b = int(be16(b)), b[2:]
	case sz == 7 && len(b) >= 4:
		n, b = int(be32(b)), b[4:]
	default:
		return Elem{}, nil, errBad
	}
	if uint(n) > uint(len(b)) { // n is negative on 32-bit targets from 0x80000000
		return Elem{}, nil, errBad
	}
	return Elem{Type: t, Data: b[:n]}, b[n:], nil
}

// Items is a sequence's elements.
func (e Elem) Items() []Elem {
	var out []Elem
	for b := e.Data; len(b) > 0; {
		x, rest, err := Parse(b)
		if err != nil {
			break
		}
		out = append(out, x)
		b = rest
	}
	return out
}

// Uint is an unsigned number's value.
func (e Elem) Uint() uint32 {
	var v uint32
	for _, c := range e.Data {
		v = v<<8 | uint32(c)
	}
	return v
}

// UUID16 is a UUID's 16-bit value (also from a 128-bit base UUID).
func (e Elem) UUID16() uint16 {
	switch len(e.Data) {
	case 2:
		return be16(e.Data)
	case 4, 16:
		return be16(e.Data[2:])
	}
	return 0
}

// Record is a service record: attribute ID to encoded element.
type Record map[uint16][]byte

// Attr is attribute id, decoded.
func (r Record) Attr(id uint16) (Elem, bool) {
	b, ok := r[id]
	if !ok {
		return Elem{}, false
	}
	e, _, err := Parse(b)
	return e, err == nil
}

// Profile is the record's version of profile uuid (0: none).
func (r Record) Profile(uuid uint16) uint16 {
	e, ok := r.Attr(AttrProfiles)
	if !ok {
		return 0
	}
	for _, p := range e.Items() {
		it := p.Items()
		if len(it) >= 2 && it[0].Type == TypeUUID && it[0].UUID16() == uuid {
			return uint16(it[1].Uint())
		}
	}
	return 0
}

// Protocol is protocol uuid's parameter: L2CAP's PSM, or AVDTP's version.
func (r Record) Protocol(uuid uint16) (uint16, bool) {
	e, ok := r.Attr(AttrProtocols)
	if !ok {
		return 0, false
	}
	for _, p := range e.Items() {
		it := p.Items()
		if len(it) >= 1 && it[0].Type == TypeUUID && it[0].UUID16() == uuid {
			if len(it) >= 2 {
				return uint16(it[1].Uint()), true
			}
			return 0, true
		}
	}
	return 0, false
}

// Features is the supported features attribute.
func (r Record) Features() uint16 {
	if e, ok := r.Attr(AttrSupportedFeatures); ok {
		return uint16(e.Uint())
	}
	return 0
}

// A2DP is a record for an A2DP source or sink.
func A2DP(handle uint32, sink bool, name string) Record {
	class, features := uint16(UUIDAudioSource), uint16(0x0001) // player
	if sink {
		class, features = UUIDAudioSink, 0x0002 // speaker
	}
	return Record{
		AttrHandle:            Uint32(handle),
		AttrClasses:           Seq(UUID16(class)),
		AttrProtocols:         Seq(Seq(UUID16(UUIDL2CAP), Uint16(l2cap.PSMAVDTP)), Seq(UUID16(UUIDAVDTP), Uint16(0x0103))),
		AttrBrowseGroups:      Seq(UUID16(UUIDPublic)),
		AttrProfiles:          Seq(Seq(UUID16(UUIDA2DP), Uint16(0x0103))),
		AttrServiceName:       Text(name),
		AttrSupportedFeatures: Uint16(features),
	}
}

// AVRCP is an AVRCP 1.6 target or controller record.
func AVRCP(handle uint32, target bool, categories uint16, name string) Record {
	classes := Seq(UUID16(UUIDRemote), UUID16(UUIDRemoteCT))
	if target {
		classes = Seq(UUID16(UUIDRemoteTG))
	}
	return Record{
		AttrHandle:            Uint32(handle),
		AttrClasses:           classes,
		AttrProtocols:         Seq(Seq(UUID16(UUIDL2CAP), Uint16(0x0017)), Seq(UUID16(UUIDAVCTP), Uint16(0x0104))),
		AttrBrowseGroups:      Seq(UUID16(UUIDPublic)),
		AttrProfiles:          Seq(Seq(UUID16(UUIDRemote), Uint16(0x0106))),
		AttrServiceName:       Text(name),
		AttrSupportedFeatures: Uint16(categories),
	}
}

// encode gives the attributes in ids (start<<16
// end) as ID, value pairs.
func (r Record) encode(ids []uint32) []byte {
	keys := make([]int, 0, len(r))
	for k := range r {
		keys = append(keys, int(k))
	}
	sort.Ints(keys)
	var parts [][]byte
	for _, k := range keys {
		for _, rg := range ids {
			if uint32(k) >= rg>>16 && uint32(k) <= rg&0xFFFF {
				parts = append(parts, Uint16(uint16(k)), r[uint16(k)])
				break
			}
		}
	}
	return Seq(parts...)
}

// has reports whether the record has every UUID in pattern.
func (r Record) has(pattern []uint16) bool {
	for _, u := range pattern {
		found := false
		for _, v := range r {
			if containsUUID(v, u) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func containsUUID(b []byte, u uint16) bool {
	e, _, err := Parse(b)
	if err != nil {
		return false
	}
	switch e.Type {
	case TypeUUID:
		return e.UUID16() == u
	case TypeSeq, TypeAlt:
		for rest := e.Data; len(rest) > 0; {
			x, r2, err := Parse(rest)
			if err != nil {
				return false
			}
			if containsUUID(rest[:len(rest)-len(r2)], u) {
				return true
			}
			_ = x
			rest = r2
		}
	}
	return false
}

// Find gets the device's records of service class uuid, all attributes.
func Find(l *l2cap.Link, uuid uint16) ([]Record, error) {
	ch, err := l.Open(l2cap.PSMSDP)
	if err != nil {
		return nil, err
	}
	defer ch.Close()
	var lists []byte
	cont := []byte{0}
	for tid := uint16(1); ; tid++ {
		params := append(Seq(UUID16(uuid)), 0x02, 0x00) // up to 512 bytes a time
		params = append(params, Seq(Uint32(0x0000FFFF))...)
		params = append(params, cont...)
		req := append([]byte{pduSearchAttrReq, byte(tid >> 8), byte(tid), byte(len(params) >> 8), byte(len(params))}, params...)
		if len(req) > ch.RemoteMTU {
			return nil, errors.New("sdp: request too long")
		}
		if err := ch.Send(req); err != nil {
			return nil, err
		}
		rsp, err := ch.Read(10 * time.Second)
		if err != nil {
			return nil, err
		}
		if len(rsp) < 5 || be16(rsp[1:]) != tid {
			return nil, errors.New("sdp: bad answer")
		}
		p := rsp[5:]
		if rsp[0] == pduError {
			return nil, errors.New("sdp: the device refused the search")
		}
		if rsp[0] != pduSearchAttrRsp || len(p) < 3 {
			return nil, errors.New("sdp: bad answer")
		}
		n := int(be16(p))
		if 2+n+1 > len(p) || 2+n+1+int(p[2+n]) > len(p) {
			return nil, errors.New("sdp: bad answer")
		}
		lists = append(lists, p[2:2+n]...)
		cont = append([]byte(nil), p[2+n:2+n+1+int(p[2+n])]...)
		if cont[0] == 0 {
			break
		}
		if tid > 50 {
			return nil, errors.New("sdp: answer never ends")
		}
	}
	all, _, err := Parse(lists)
	if err != nil {
		return nil, err
	}
	var recs []Record
	for _, re := range all.Items() {
		r := Record{}
		for rest := re.Data; len(rest) > 0; {
			id, r2, err := Parse(rest)
			if err != nil {
				break
			}
			_, r3, err := Parse(r2)
			if err != nil {
				break
			}
			r[uint16(id.Uint())] = append([]byte(nil), r2[:len(r2)-len(r3)]...)
			rest = r3
		}
		recs = append(recs, r)
	}
	return recs, nil
}

// Serve answers searches on the mux with records.
func Serve(m *l2cap.Mux, recs ...Record) {
	m.Listen(l2cap.PSMSDP, func(ch *l2cap.Channel) {
		for {
			req, err := ch.Read(0)
			if err != nil {
				return
			}
			if rsp := answer(recs, req, ch.RemoteMTU); rsp != nil {
				if ch.Send(rsp) != nil {
					return
				}
			}
		}
	})
}

func answer(recs []Record, req []byte, mtu int) []byte {
	if len(req) < 5 {
		return nil
	}
	tid := req[1:3]
	p := req[5:]
	errorRsp := func(code uint16) []byte {
		return []byte{pduError, tid[0], tid[1], 0, 2, byte(code >> 8), byte(code)}
	}
	if int(be16(req[3:])) != len(p) {
		return errorRsp(0x0004) // invalid PDU size
	}
	var pattern []uint16
	var handle uint32
	switch req[0] {
	case pduSearchReq, pduSearchAttrReq:
		e, rest, err := Parse(p)
		if err != nil || e.Type != TypeSeq {
			return errorRsp(0x0003)
		}
		for _, u := range e.Items() {
			pattern = append(pattern, u.UUID16())
		}
		p = rest
	case pduAttrReq:
		if len(p) < 4 {
			return errorRsp(0x0003)
		}
		handle, p = be32(p), p[4:]
	default:
		return errorRsp(0x0003) // invalid syntax
	}
	if len(p) < 2 {
		return errorRsp(0x0003)
	}
	max := int(be16(p))
	p = p[2:]
	var body []byte
	if req[0] == pduSearchReq {
		var hs []byte
		k := 0
		for _, r := range recs {
			if r.has(pattern) && k < max {
				hs = append(hs, r[AttrHandle][1:5]...)
				k++
			}
		}
		if len(p) < 1 {
			return errorRsp(0x0003)
		}
		body = append([]byte{byte(k >> 8), byte(k), byte(k >> 8), byte(k)}, hs...)
		body = append(body, 0)
		return append([]byte{pduSearchRsp, tid[0], tid[1], byte(len(body) >> 8), byte(len(body))}, body...)
	}
	e, rest, err := Parse(p)
	if err != nil || e.Type != TypeSeq || len(rest) < 1 {
		return errorRsp(0x0003)
	}
	var ids []uint32
	for _, x := range e.Items() {
		switch len(x.Data) {
		case 2:
			v := x.Uint()
			ids = append(ids, v<<16|v)
		case 4:
			ids = append(ids, x.Uint())
		}
	}
	cont := rest
	var full []byte
	if req[0] == pduAttrReq {
		for _, r := range recs {
			if e, ok := r.Attr(AttrHandle); ok && e.Uint() == handle {
				full = r.encode(ids)
			}
		}
		if full == nil {
			return errorRsp(0x0002) // invalid record handle
		}
	} else {
		var lists [][]byte
		for _, r := range recs {
			if r.has(pattern) {
				lists = append(lists, r.encode(ids))
			}
		}
		full = Seq(lists...)
	}
	off := 0
	if len(cont) >= 3 && cont[0] == 2 {
		off = int(be16(cont[1:]))
		if off > len(full) {
			return errorRsp(0x0005) // invalid continuation state
		}
	}
	if room := mtu - 5 - 2 - 3; max > room {
		max = room
	}
	if max < 1 {
		max = 1
	}
	part := full[off:]
	next := []byte{0}
	if len(part) > max {
		part = part[:max]
		o := off + max
		next = []byte{2, byte(o >> 8), byte(o)}
	}
	body = append([]byte{byte(len(part) >> 8), byte(len(part))}, part...)
	body = append(body, next...)
	id := byte(pduSearchAttrRsp)
	if req[0] == pduAttrReq {
		id = pduAttrRsp
	}
	return append([]byte{id, tid[0], tid[1], byte(len(body) >> 8), byte(len(body))}, body...)
}
