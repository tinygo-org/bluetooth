package hci

import (
	"bytes"
	"errors"
	"testing"

	"tinygo.org/x/bluetooth/ble"
)

var errTestWrite = errors.New("test write error")

var testUUID128 = ble.NewUUID([16]byte{
	0x6e, 0x40, 0x00, 0x01, 0xb5, 0xa3, 0xf3, 0x93,
	0xe0, 0xa9, 0xe5, 0x0e, 0x24, 0xdc, 0xca, 0x9e,
})

func TestATTServiceMarshalRoundTrip(t *testing.T) {
	for _, uuid := range []ble.UUID{ble.New16BitUUID(0x180f), testUUID128} {
		in := Service{StartHandle: 0x0001, EndHandle: 0x0005, UUID: uuid}
		var buf [20]byte
		n, _ := in.marshal(buf[:])

		var out Service
		m, err := out.unmarshal(buf[:n])
		if err != nil || m != n || out != in {
			t.Errorf("unmarshal = %+v, %d, %v; want %+v, %d", out, m, err, in, n)
		}
	}
}

func TestATTCharacteristicMarshalRoundTrip(t *testing.T) {
	for _, uuid := range []ble.UUID{ble.New16BitUUID(0x2a19), testUUID128} {
		in := Characteristic{StartHandle: 0x0002, Properties: 0x12, ValueHandle: 0x0003, UUID: uuid}
		var buf [21]byte
		n, _ := in.marshal(buf[:])

		var out Characteristic
		m, err := out.unmarshal(buf[:n])
		if err != nil || m != n || out.StartHandle != in.StartHandle ||
			out.Properties != in.Properties || out.ValueHandle != in.ValueHandle || out.UUID != in.UUID {
			t.Errorf("unmarshal = %+v, %d, %v; want %+v, %d", out, m, err, in, n)
		}
	}
}

func TestATTUnmarshalShortBuffers(t *testing.T) {
	if _, err := (&Service{}).unmarshal(make([]byte, 3)); err != errInvalidPayloadLength {
		t.Errorf("Service.unmarshal = %v; want errInvalidPayloadLength", err)
	}
	if _, err := (&Characteristic{}).unmarshal(make([]byte, 4)); err != errInvalidPayloadLength {
		t.Errorf("Characteristic.unmarshal = %v; want errInvalidPayloadLength", err)
	}
	if _, err := (&Descriptor{}).unmarshal(make([]byte, 1)); err != errInvalidPayloadLength {
		t.Errorf("Descriptor.unmarshal = %v; want errInvalidPayloadLength", err)
	}
}

func TestATTAttributeMarshal(t *testing.T) {
	for _, tc := range []struct {
		name string
		attr attribute
		want []byte
	}{
		{"16 bit value", attribute{typ: AttributeTypeCharacteristicValue, handle: 3, uuid: ble.New16BitUUID(0x2a19)},
			[]byte{0x03, 0x00, 0x19, 0x2a}},
		{"16 bit descriptor", attribute{typ: AttributeTypeDescriptor, handle: 4, uuid: UUIDClientCharacteristicConfig.UUID()},
			[]byte{0x04, 0x00, 0x02, 0x29}},
		{"128 bit value", attribute{typ: AttributeTypeCharacteristicValue, handle: 5, uuid: testUUID128},
			append([]byte{0x05, 0x00}, uuidLE(testUUID128)...)},
		{"service", attribute{typ: AttributeTypeService, handle: 1, value: []byte{0x0f, 0x18}},
			[]byte{0x01, 0x00, 0x0f, 0x18}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf [18]byte
			n, _ := tc.attr.marshal(buf[:])
			if !bytes.Equal(buf[:n], tc.want) {
				t.Errorf("marshal = %#v; want %#v", buf[:n], tc.want)
			}
			if got := tc.attr.length() + 2; got != n {
				t.Errorf("length = %d; want %d", got, n-2)
			}
		})
	}
}

func uuidLE(u ble.UUID) []byte {
	b := u.BytesLittleEndian()
	return b[:]
}

func TestATTClientRequestsOnAnUnknownConnection(t *testing.T) {
	s, f := newTestATT(t)
	const unknown = 0x0099

	for name, req := range map[string]func() error{
		"ReadByGroupReq": func() error { return s.ATT.ReadByGroupReq(unknown, 1, 0xffff, UUIDPrimaryService) },
		"ReadByTypeReq":  func() error { return s.ATT.ReadByTypeReq(unknown, 1, 0xffff, UUIDCharacteristic) },
		"FindInfoReq":    func() error { return s.ATT.FindInfoReq(unknown, 1, 0xffff) },
		"ReadReq":        func() error { return s.ATT.ReadReq(unknown, 3) },
		"WriteReq":       func() error { return s.ATT.WriteReq(unknown, 3, []byte{1}) },
		"WriteCmd":       func() error { return s.ATT.WriteCmd(unknown, 3, []byte{1}) },
		"MTUReq":         func() error { return s.ATT.MTUReq(unknown) },
	} {
		if err := req(); err != ErrATTUnknownConnection {
			t.Errorf("%s = %v; want ErrATTUnknownConnection", name, err)
		}
	}
	if len(f.tx) != 0 {
		t.Errorf("wrote %d packets; want none", len(f.tx))
	}
}

func TestATTClientRequestsReturnAWriteError(t *testing.T) {
	s, f := newTestATT(t)

	for name, req := range map[string]func() error{
		"ReadByGroupReq": func() error { return s.ATT.ReadByGroupReq(testConnHandle, 1, 0xffff, UUIDPrimaryService) },
		"ReadByTypeReq":  func() error { return s.ATT.ReadByTypeReq(testConnHandle, 1, 0xffff, UUIDCharacteristic) },
		"FindInfoReq":    func() error { return s.ATT.FindInfoReq(testConnHandle, 1, 0xffff) },
		"ReadReq":        func() error { return s.ATT.ReadReq(testConnHandle, 3) },
		"WriteReq":       func() error { return s.ATT.WriteReq(testConnHandle, 3, []byte{1}) },
		"WriteCmd":       func() error { return s.ATT.WriteCmd(testConnHandle, 3, []byte{1}) },
		"MTUReq":         func() error { return s.ATT.MTUReq(testConnHandle) },
		"SendNotification": func() error {
			return s.ATT.SendNotification(3, []byte{1})
		},
	} {
		f.writeErr = errTestWrite
		if err := req(); err != errTestWrite {
			t.Errorf("%s = %v; want errTestWrite", name, err)
		}
	}

	// The failed writes gave their buffers back, so a later send still works.
	if err := s.ATT.WriteCmd(testConnHandle, 3, []byte{1}); err != nil {
		t.Errorf("WriteCmd after the failures = %v; want nil", err)
	}
}

func TestATTWaitUntilResponse(t *testing.T) {
	t.Run("unknown connection", func(t *testing.T) {
		s, _ := newTestATT(t)
		if err := s.ATT.waitUntilResponse(0x0099); err != ErrATTUnknownConnection {
			t.Errorf("waitUntilResponse = %v; want ErrATTUnknownConnection", err)
		}
	})

	t.Run("poll error", func(t *testing.T) {
		s, f := newTestATT(t, []byte{1, 2, 3, 4})
		f.readErr = errFakeRead
		if err := s.ATT.ReadReq(testConnHandle, 3); err != errFakeRead {
			t.Errorf("ReadReq = %v; want errFakeRead", err)
		}
	})

	t.Run("disconnect while waiting", func(t *testing.T) {
		s, f := newTestATT(t)
		f.replies = [][]byte{event(EventDisconnComplete, 0x00, 0x40, 0x00, ReasonRemoteUserTerminated)}
		if err := s.ATT.ReadReq(testConnHandle, 3); err != ErrATTUnknownConnection {
			t.Errorf("ReadReq = %v; want ErrATTUnknownConnection", err)
		}
	})
}

func TestATTHandleDataOnAnUnknownConnection(t *testing.T) {
	s, f := newTestATT(t)

	if err := s.ATT.handleData(0x0099, []byte{OpMTUReq, 0x40, 0x00}); err != ErrATTUnknownConnection {
		t.Errorf("handleData = %v; want ErrATTUnknownConnection", err)
	}
	if len(f.tx) != 0 {
		t.Errorf("wrote %d packets; want none", len(f.tx))
	}
}

func TestATTSendErrorOnAnUnknownConnection(t *testing.T) {
	s, _ := newTestATT(t)

	if err := s.ATT.sendError(0x0099, OpReadReq, 3, ble.ErrAttNotFound); err != ErrATTUnknownConnection {
		t.Errorf("sendError = %v; want ErrATTUnknownConnection", err)
	}
}

func TestATTMalformedListResponses(t *testing.T) {
	for _, tc := range []struct {
		name string
		pdu  []byte
	}{
		{"read by type with zero length", []byte{OpReadByTypeResponse, 0x00, 0x01, 0x02}},
		{"read by type with length past the end", []byte{OpReadByTypeResponse, 0x07, 0x01, 0x02}},
		{"read by type entry too short", []byte{OpReadByTypeResponse, 0x03, 0x01, 0x02, 0x03}},
		{"read by group with zero length", []byte{OpReadByGroupResponse, 0x00, 0x01, 0x02}},
		{"read by group entry too short", []byte{OpReadByGroupResponse, 0x02, 0x01, 0x02}},
		{"find info with unknown format", []byte{OpFindInfoResponse, 0x03, 0x01, 0x00, 0x02, 0x29}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := pendingATT(t)

			err := s.ATT.handleData(testConnHandle, tc.pdu)
			if err != ErrInvalidPacket && err != errInvalidPayloadLength {
				t.Errorf("handleData = %v; want ErrInvalidPacket or errInvalidPayloadLength", err)
			}

			cd, _ := s.ATT.ConnectionData(testConnHandle)
			if len(cd.Services) != 0 || len(cd.Characteristics) != 0 || len(cd.Descriptors) != 0 {
				t.Errorf("stored %d services, %d characteristics, %d descriptors; want none",
					len(cd.Services), len(cd.Characteristics), len(cd.Descriptors))
			}
		})
	}
}

func TestATTOpcodesWithNoAction(t *testing.T) {
	// These are accepted and ignored, with no answer.
	for _, pdu := range [][]byte{
		{OpHandleInd, 3, 0, 1},
		{OpHandleCNF},
		{OpSignedWriteCmd, 3, 0, 1},
		{0xff, 1, 2, 3},
	} {
		s, f := newTestATT(t)
		if err := s.ATT.handleData(testConnHandle, pdu); err != nil {
			t.Errorf("handleData(%#x) = %v; want nil", pdu[0], err)
		}
		if len(f.tx) != 0 {
			t.Errorf("handleData(%#x) wrote %d packets; want none", pdu[0], len(f.tx))
		}
	}
}

func TestATTUnsupportedRequests(t *testing.T) {
	for _, pdu := range [][]byte{
		{OpReadMultiReq, 3, 0, 4, 0},
		{OpPrepWriteReq, 3, 0, 0, 0},
		{OpExecWriteReq, 1},
		{0x20, 3, 0, 4, 0}, // Read Multiple Variable Request
	} {
		s, f := newTestATT(t)
		if err := s.ATT.handleData(testConnHandle, pdu); err != nil {
			t.Fatalf("handleData(%#x) = %v; want nil", pdu[0], err)
		}
		wantError(t, sentPDU(t, f, 0), pdu[0], 0, ble.ErrAttRequestNotSupported)
	}
}

func TestATTServerFindByType(t *testing.T) {
	long := testUUID128.BytesLittleEndian()

	for _, tc := range []struct {
		name       string
		start, end uint16
		typ        ShortUUID
		value      []byte
		want       []byte
		wantCode   ble.AttributeProtocolError
	}{
		{name: "one service", start: 1, end: 0xffff, typ: UUIDPrimaryService, value: []byte{0x01, 0x18}, want: []byte{5, 0, 8, 0}},
		{name: "two services", start: 1, end: 0xffff, typ: UUIDPrimaryService, value: []byte{0x0f, 0x18}, want: []byte{1, 0, 4, 0, 9, 0, 12, 0}},
		{name: "128 bit UUID", start: 1, end: 0xffff, typ: UUIDPrimaryService, value: long[:], want: []byte{13, 0, 16, 0}},
		{name: "start after the first", start: 2, end: 0xffff, typ: UUIDPrimaryService, value: []byte{0x0f, 0x18}, want: []byte{9, 0, 12, 0}},
		{name: "end before the last", start: 1, end: 8, typ: UUIDPrimaryService, value: []byte{0x0f, 0x18}, want: []byte{1, 0, 4, 0}},
		{name: "not found", start: 1, end: 0xffff, typ: UUIDPrimaryService, value: []byte{0x0a, 0x18}, wantCode: ble.ErrAttNotFound},
		{name: "no value", start: 1, end: 0xffff, typ: UUIDPrimaryService, wantCode: ble.ErrAttNotFound},
		{name: "other type", start: 1, end: 0xffff, typ: UUIDCharacteristic, value: []byte{0x0f, 0x18}, wantCode: ble.ErrAttNotFound},
		{name: "zero start", start: 0, end: 0xffff, typ: UUIDPrimaryService, value: []byte{0x0f, 0x18}, wantCode: ble.ErrAttInvalidHandle},
		{name: "start after end", start: 5, end: 4, typ: UUIDPrimaryService, value: []byte{0x0f, 0x18}, wantCode: ble.ErrAttInvalidHandle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newTestATT(t)
			s.ATT.AddLocalService(1, 4, ble.New16BitUUID(0x180f))
			s.ATT.AddLocalService(5, 8, ble.New16BitUUID(0x1801))
			s.ATT.AddLocalService(9, 12, ble.New16BitUUID(0x180f))
			s.ATT.AddLocalService(13, 16, testUUID128)

			pdu := []byte{OpFindByTypeReq, byte(tc.start), byte(tc.start >> 8), byte(tc.end), byte(tc.end >> 8), byte(tc.typ), byte(tc.typ >> 8)}
			if err := s.ATT.handleData(testConnHandle, append(pdu, tc.value...)); err != nil {
				t.Fatalf("handleData: %v", err)
			}

			got := sentPDU(t, f, 0)
			if tc.want == nil {
				wantError(t, got, OpFindByTypeReq, tc.start, tc.wantCode)
				return
			}
			if want := append([]byte{OpFindByTypeResponse}, tc.want...); !bytes.Equal(got, want) {
				t.Errorf("response = %x; want %x", got, want)
			}
		})
	}
}

func TestATTServerFindByTypeFitsTheMTU(t *testing.T) {
	s, f := newTestATT(t)
	for i := range uint16(10) {
		s.ATT.AddLocalService(i+1, i+1, ble.New16BitUUID(0x180f))
	}

	if err := s.ATT.handleData(testConnHandle, []byte{OpFindByTypeReq, 1, 0, 0xff, 0xff, 0x00, 0x28, 0x0f, 0x18}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	// Five entries of 4 bytes fit in the default MTU of 23.
	if n := len(sentPDU(t, f, 0)); n != 21 {
		t.Errorf("response is %d bytes; want 21", n)
	}
}

func TestATTMTURequestWriteError(t *testing.T) {
	s, f := newTestATT(t)
	f.writeErr = errTestWrite

	if err := s.ATT.handleData(testConnHandle, []byte{OpMTUReq, 0x40, 0x00}); err != errTestWrite {
		t.Errorf("handleData = %v; want errTestWrite", err)
	}
}

func TestATTServerReadByGroupStopsAtAUUIDSizeChange(t *testing.T) {
	s, f := newTestATT(t)
	s.ATT.AddLocalService(0x0001, 0x0003, ble.New16BitUUID(0x180f))
	s.ATT.AddLocalService(0x0004, 0x0006, testUUID128)

	if err := s.ATT.handleReadByGroupReq(testConnHandle, 1, 0xffff, UUIDPrimaryService); err != nil {
		t.Fatalf("handleReadByGroupReq: %v", err)
	}

	want := []byte{OpReadByGroupResponse, 6, 0x01, 0x00, 0x03, 0x00, 0x0f, 0x18}
	if got := sentPDU(t, f, 0); !bytes.Equal(got, want) {
		t.Errorf("response = %#v; want %#v", got, want)
	}
}

func TestATTServerReadByTypeStopsAtAUUIDSizeChange(t *testing.T) {
	s, f := newTestATT(t)
	s.ATT.AddLocalCharacteristic(0x0002, 0x02, 0x0003, ble.New16BitUUID(0x2a19), CharacteristicHandler{})
	s.ATT.AddLocalCharacteristic(0x0004, 0x02, 0x0005, testUUID128, CharacteristicHandler{})

	if err := s.ATT.handleReadByTypeReq(testConnHandle, 1, 0xffff, UUIDCharacteristic); err != nil {
		t.Fatalf("handleReadByTypeReq: %v", err)
	}

	want := []byte{OpReadByTypeResponse, 7, 0x02, 0x00, 0x02, 0x03, 0x00, 0x19, 0x2a}
	if got := sentPDU(t, f, 0); !bytes.Equal(got, want) {
		t.Errorf("response = %#v; want %#v", got, want)
	}
}

func TestATTServerReadByTypeFitsTheMTU(t *testing.T) {
	s, f := newTestATT(t)
	for i := uint16(0); i < 5; i++ {
		s.ATT.AddLocalCharacteristic(2+2*i, 0x02, 3+2*i, ble.New16BitUUID(0x2a19), CharacteristicHandler{})
	}

	if err := s.ATT.handleReadByTypeReq(testConnHandle, 1, 0xffff, UUIDCharacteristic); err != nil {
		t.Fatalf("handleReadByTypeReq: %v", err)
	}

	// Three 7 byte entries fill the 23 byte default MTU.
	if got := sentPDU(t, f, 0); len(got) != 2+3*7 {
		t.Errorf("response is %d bytes; want %d", len(got), 2+3*7)
	}
}

func TestATTServerFindInfoFitsTheMTU(t *testing.T) {
	s, f := newTestATT(t)
	for i := 0; i < 8; i++ {
		s.ATT.AddLocalAttribute(AttributeTypeDescriptor, 0, ble.New16BitUUID(0x2900+uint16(i)), 0, nil)
	}

	if err := s.ATT.handleFindInfoReq(testConnHandle, 1, 0xffff); err != nil {
		t.Fatalf("handleFindInfoReq: %v", err)
	}

	got := sentPDU(t, f, 0)
	if len(got) > DefaultMTU || got[1] != attFindInfoFormat16Bit {
		t.Errorf("response = %#v; want format 1 within %d bytes", got, DefaultMTU)
	}
}

func TestATTServerResponsesReturnAWriteError(t *testing.T) {
	setup := func(t *testing.T) (*Stack, *fakeTransport) {
		s, f := newTestATT(t)
		s.ATT.AddLocalService(0x0001, 0x0003, ble.New16BitUUID(0x180f))
		s.ATT.AddLocalCharacteristic(0x0002, 0x02, 0x0003, ble.New16BitUUID(0x2a19), CharacteristicHandler{})
		s.ATT.AddLocalAttribute(AttributeTypeService, 0, UUIDPrimaryService.UUID(), 0, []byte{0x0f, 0x18})
		f.writeErr = errTestWrite
		return s, f
	}

	for _, tc := range []struct {
		name string
		pdu  []byte
	}{
		{"read by group", []byte{OpReadByGroupReq, 1, 0, 0xff, 0xff, 0x00, 0x28}},
		{"read by group nothing found", []byte{OpReadByGroupReq, 0x10, 0, 0xff, 0xff, 0x00, 0x28}},
		{"read by group unknown type", []byte{OpReadByGroupReq, 1, 0, 0xff, 0xff, 0x01, 0x28}},
		{"read by type", []byte{OpReadByTypeReq, 1, 0, 0xff, 0xff, 0x03, 0x28}},
		{"read by type nothing found", []byte{OpReadByTypeReq, 0x10, 0, 0xff, 0xff, 0x03, 0x28}},
		{"read by type unknown type", []byte{OpReadByTypeReq, 1, 0, 0xff, 0xff, 0x00, 0x28}},
		{"find info", []byte{OpFindInfoReq, 1, 0, 0xff, 0xff}},
		{"find info nothing found", []byte{OpFindInfoReq, 0x10, 0, 0xff, 0xff}},
		{"read unknown handle", []byte{OpReadReq, 0x50, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := setup(t)
			if err := s.ATT.handleData(testConnHandle, tc.pdu); err != errTestWrite {
				t.Errorf("handleData = %v; want errTestWrite", err)
			}
		})
	}
}

func TestATTServerReadEdges(t *testing.T) {
	t.Run("descriptor without ReadCCCD", func(t *testing.T) {
		s, f := newTestATT(t)
		val := addTestCharacteristic(s, CharacteristicHandler{})
		cccd := s.ATT.AddLocalAttribute(AttributeTypeDescriptor, val-1, UUIDClientCharacteristicConfig.UUID(), 0, nil)

		if err := s.ATT.handleData(testConnHandle, []byte{OpReadReq, byte(cccd), byte(cccd >> 8)}); err != nil {
			t.Fatalf("handleData: %v", err)
		}
		wantError(t, sentPDU(t, f, 0), OpReadReq, cccd, ble.ErrAttReadNotPermitted)
	})

	t.Run("ReadCCCD error", func(t *testing.T) {
		s, f := newTestATT(t)
		val := addTestCharacteristic(s, CharacteristicHandler{
			ReadCCCD: func() (uint16, error) { return 0, errTestRead },
		})
		cccd := s.ATT.AddLocalAttribute(AttributeTypeDescriptor, val-1, UUIDClientCharacteristicConfig.UUID(), 0, nil)

		if err := s.ATT.handleData(testConnHandle, []byte{OpReadReq, byte(cccd), byte(cccd >> 8)}); err != nil {
			t.Fatalf("handleData: %v", err)
		}
		wantError(t, sentPDU(t, f, 0), OpReadReq, cccd, ble.ErrAttReadNotPermitted)
	})

	t.Run("value with no characteristic", func(t *testing.T) {
		s, f := newTestATT(t)
		val := s.ATT.AddLocalAttribute(AttributeTypeCharacteristicValue, 0x0050, ble.New16BitUUID(0x2a19), 0, nil)

		if err := s.ATT.handleData(testConnHandle, []byte{OpReadReq, byte(val), byte(val >> 8)}); err != nil {
			t.Fatalf("handleData: %v", err)
		}
		wantError(t, sentPDU(t, f, 0), OpReadReq, val, ble.ErrAttReadNotPermitted)
	})
}

func TestATTServerWriteEdges(t *testing.T) {
	failWrite := func([]byte) (int, error) { return 0, errTestWrite }
	failCCCD := func(uint16) error { return errTestWrite }
	okWrite := func(d []byte) (int, error) { return len(d), nil }
	okCCCD := func(uint16) error { return nil }

	for _, tc := range []struct {
		name     string
		handler  CharacteristicHandler
		cccd     bool
		writeErr bool
		wantErr  error
		wantCode ble.AttributeProtocolError
	}{
		{name: "WriteValue error", handler: CharacteristicHandler{WriteValue: failWrite}, wantCode: ble.ErrAttWriteNotPermitted},
		{name: "WriteCCCD error", handler: CharacteristicHandler{WriteCCCD: failCCCD}, cccd: true, wantCode: ble.ErrAttWriteNotPermitted},
		{name: "value response write error", handler: CharacteristicHandler{WriteValue: okWrite}, writeErr: true, wantErr: errTestWrite},
		{name: "CCCD response write error", handler: CharacteristicHandler{WriteCCCD: okCCCD}, cccd: true, writeErr: true, wantErr: errTestWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := newTestATT(t)
			target := addTestCharacteristic(s, tc.handler)
			if tc.cccd {
				target = s.ATT.AddLocalAttribute(AttributeTypeDescriptor, target-1, UUIDClientCharacteristicConfig.UUID(), 0, nil)
			}
			if tc.writeErr {
				f.writeErr = errTestWrite
			}

			pdu := []byte{OpWriteReq, byte(target), byte(target >> 8), 0x01, 0x00}
			if err := s.ATT.handleData(testConnHandle, pdu); err != tc.wantErr {
				t.Fatalf("handleData = %v; want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil {
				wantError(t, sentPDU(t, f, 0), OpWriteReq, target, tc.wantCode)
			}
		})
	}
}

func TestATTServerWriteToAServiceIsAnError(t *testing.T) {
	s, f := newTestATT(t)
	svc := s.ATT.AddLocalAttribute(AttributeTypeService, 0, UUIDPrimaryService.UUID(), 0, []byte{0x0f, 0x18})

	if err := s.ATT.handleData(testConnHandle, []byte{OpWriteReq, byte(svc), byte(svc >> 8), 0x01}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	wantError(t, sentPDU(t, f, 0), OpWriteReq, svc, ble.ErrAttWriteNotPermitted)
}

func TestATTClientWriteResponse(t *testing.T) {
	s, _ := pendingATT(t)

	if err := s.ATT.handleData(testConnHandle, []byte{OpWriteResponse}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if cd, _ := s.ATT.ConnectionData(testConnHandle); !cd.responded {
		t.Error("responded = false; want true")
	}
}

func TestATTLastError(t *testing.T) {
	s, _ := pendingATT(t)

	if _, ok := s.ATT.LastError(0x0099); ok {
		t.Error("LastError on an unknown connection = true; want false")
	}
	if _, ok := s.ATT.LastError(testConnHandle); ok {
		t.Error("LastError before an error = true; want false")
	}

	if err := s.ATT.handleData(testConnHandle, []byte{OpError, OpReadReq, 0x03, 0x00, 0x02}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	got, ok := s.ATT.LastError(testConnHandle)
	want := AttributeError{Opcode: OpReadReq, Handle: 3, Code: ble.AttributeProtocolError(0x02)}
	if !ok || got != want {
		t.Errorf("LastError = %+v, %v; want %+v, true", got, ok, want)
	}
}

func wantError(t *testing.T, got []byte, opcode uint8, handle uint16, code ble.AttributeProtocolError) {
	t.Helper()

	want := []byte{OpError, opcode, byte(handle), byte(handle >> 8), code.Code()}
	if !bytes.Equal(got, want) {
		t.Errorf("response = %#v; want %#v", got, want)
	}
}
