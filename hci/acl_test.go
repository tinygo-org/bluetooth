package hci

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// aclFragment is one ACL packet with the given packet boundary flags and
// payload, as a controller sends it.
func aclFragment(handle, flags uint16, payload []byte) []byte {
	pkt := make([]byte, 5+len(payload))
	pkt[0] = PacketACLData
	binary.LittleEndian.PutUint16(pkt[1:], handle|flags)
	binary.LittleEndian.PutUint16(pkt[3:], uint16(len(payload)))
	copy(pkt[5:], payload)

	return pkt
}

// l2capPDU is an L2CAP basic frame with its 4 byte header.
func l2capPDU(cid uint16, data []byte) []byte {
	pdu := make([]byte, 4+len(data))
	binary.LittleEndian.PutUint16(pdu[0:], uint16(len(data)))
	binary.LittleEndian.PutUint16(pdu[2:], cid)
	copy(pdu[4:], data)

	return pdu
}

func testData(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i)
	}

	return data
}

func TestSendACLPacketFitsInOneFragment(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)

	data := testData(23)
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, data); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}

	want := aclFragment(testConnHandle, aclFirstNonFlushable, l2capPDU(CIDATT, data))
	if len(f.tx) != 1 || !bytes.Equal(f.tx[0], want) {
		t.Errorf("wrote %#v; want %#v", f.tx, want)
	}
}

func TestSendACLPacketFragments(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)

	// 60 bytes of data plus the 4 byte L2CAP header is 64 bytes, so a 27 byte
	// ACL data length gives fragments of 27, 27 and 10 bytes.
	data := testData(60)
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, data); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}

	pdu := l2capPDU(CIDATT, data)
	want := [][]byte{
		aclFragment(testConnHandle, aclFirstNonFlushable, pdu[0:27]),
		aclFragment(testConnHandle, aclContinuing, pdu[27:54]),
		aclFragment(testConnHandle, aclContinuing, pdu[54:]),
	}
	if len(f.tx) != len(want) {
		t.Fatalf("wrote %d fragments; want %d", len(f.tx), len(want))
	}
	for i := range want {
		if !bytes.Equal(f.tx[i], want[i]) {
			t.Errorf("fragment %d = %#v; want %#v", i, f.tx[i], want[i])
		}
	}
}

func TestSendACLPacketUsesTheControllerLength(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)
	s.HCI.setBufferSize(251, 8)

	// 247 bytes plus the header is exactly one 251 byte fragment.
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(247)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if len(f.tx) != 1 || len(f.tx[0]) != 5+251 {
		t.Fatalf("wrote %d fragments; want one of 256 bytes", len(f.tx))
	}

	// One more byte needs a second fragment.
	f.tx = nil
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(248)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if len(f.tx) != 2 || len(f.tx[1]) != 5+1 {
		t.Fatalf("wrote %d fragments; want 2 with a 1 byte tail", len(f.tx))
	}
	if flags := binary.LittleEndian.Uint16(f.tx[1][1:]) & 0x3000; flags != aclContinuing {
		t.Errorf("second fragment flags = %#x; want %#x", flags, aclContinuing)
	}
}

func TestSendACLPacketTooLong(t *testing.T) {
	s := newTestStack(&fakeTransport{})

	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, make([]byte, 0xffff)); err != errInvalidPayloadLength {
		t.Errorf("SendACLPacket = %v; want errInvalidPayloadLength", err)
	}
}
