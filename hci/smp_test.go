package hci

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestSMPPairingIsRejected(t *testing.T) {
	for _, tc := range []struct {
		name string
		pdu  []byte
	}{
		{"pairing request", []byte{smpPairingRequest, 0x03, 0x00, 0x2d, 0x10, 0x0f, 0x0f}},
		{"security request", []byte{smpSecurityRequest, 0x2d}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeTransport{rx: [][]byte{aclPacket(testConnHandle, CIDSecurity, tc.pdu)}}
			s := newTestStack(f)

			if err := s.HCI.Poll(); err != nil {
				t.Fatalf("Poll: %v", err)
			}
			if len(f.tx) != 1 {
				t.Fatalf("wrote %d packets; want 1", len(f.tx))
			}

			pkt := f.tx[0]
			if cid := binary.LittleEndian.Uint16(pkt[7:]); cid != CIDSecurity {
				t.Fatalf("CID = %#x; want the security channel", cid)
			}
			want := []byte{smpPairingFailed, smpReasonPairingNotSupported}
			if got := pkt[9:]; !bytes.Equal(got, want) {
				t.Errorf("reply = %#v; want %#v", got, want)
			}
		})
	}
}

func TestSMPOtherCodesAreIgnored(t *testing.T) {
	for _, pdu := range [][]byte{
		{},
		{smpPairingFailed, smpReasonPairingNotSupported},
		{0xff},
	} {
		f := &fakeTransport{rx: [][]byte{aclPacket(testConnHandle, CIDSecurity, pdu)}}
		s := newTestStack(f)

		if err := s.HCI.Poll(); err != nil {
			t.Fatalf("Poll(%#v): %v", pdu, err)
		}
		if len(f.tx) != 0 {
			t.Errorf("wrote %d packets for %#v; want 0", len(f.tx), pdu)
		}
	}
}
