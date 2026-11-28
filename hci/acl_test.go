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

// numCompleted is a Number Of Completed Packets event for one handle.
func numCompleted(handle, count uint16) []byte {
	return event(EventNumCompPkts, 1, byte(handle), byte(handle>>8), byte(count), byte(count>>8))
}

func TestSendACLPacketWaitsForABuffer(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)
	s.HCI.setBufferSize(27, 2)
	s.HCI.addConn(testConnHandle)

	// Two fragments fill both controller buffers.
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(40)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if s.HCI.pendingPkt != 2 || s.HCI.PendingPackets(testConnHandle) != 2 {
		t.Fatalf("pending = %d/%d; want 2/2", s.HCI.pendingPkt, s.HCI.PendingPackets(testConnHandle))
	}

	// With no buffer free and nothing completed, the send times out before
	// it writes anything.
	f.tx = nil
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(1)); err != ErrTimeout {
		t.Fatalf("SendACLPacket = %v; want ErrTimeout", err)
	}
	if len(f.tx) != 0 {
		t.Fatalf("wrote %d packets with no buffer free; want 0", len(f.tx))
	}

	// A completed packet frees one buffer, so the send goes out.
	f.rx = [][]byte{numCompleted(testConnHandle, 1)}
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(1)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if len(f.tx) != 1 {
		t.Fatalf("wrote %d packets; want 1", len(f.tx))
	}
	if s.HCI.pendingPkt != 2 {
		t.Errorf("pendingPkt = %d; want 2", s.HCI.pendingPkt)
	}
}

func TestSendACLPacketWaitsBetweenFragments(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)
	s.HCI.setBufferSize(27, 1)

	// One buffer and three fragments, so each later fragment needs a
	// completion first.
	f.replies = [][]byte{numCompleted(testConnHandle, 1), numCompleted(testConnHandle, 1)}
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(60)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if len(f.tx) != 3 {
		t.Fatalf("wrote %d fragments; want 3", len(f.tx))
	}
}

func TestBufferWaitLeavesOtherPacketsForPoll(t *testing.T) {
	// An ATT request waits in front of the completion. The wait takes the
	// completion and leaves the request for Poll to handle in order.
	s, f := newTestATT(t)
	s.HCI.setBufferSize(27, 1)
	s.HCI.pendingPkt = 1

	f.rx = [][]byte{attPacket(OpMTUReq, 0x40, 0x00), numCompleted(testConnHandle, 1)}
	if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(1)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if len(f.tx) != 1 {
		t.Fatalf("wrote %d packets; want 1", len(f.tx))
	}

	// The MTU response needs a buffer as well.
	s.HCI.pendingPkt = 0
	if err := s.HCI.Poll(); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if got := sentPDU(t, f, 1); got[0] != OpMTUResponse {
		t.Errorf("response opcode = %#x; want OpMTUResponse", got[0])
	}
}

func TestNumCompletedPacketsPerConnection(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	s.HCI.addConn(0x0040)
	s.HCI.addConn(0x0041)
	s.HCI.conns[0].pending = 3
	s.HCI.conns[1].pending = 2
	s.HCI.pendingPkt = 5

	if err := s.HCI.handleEventData(numCompleted(0x0041, 2)[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if s.HCI.PendingPackets(0x0040) != 3 || s.HCI.PendingPackets(0x0041) != 0 {
		t.Errorf("pending = %d/%d; want 3/0", s.HCI.PendingPackets(0x0040), s.HCI.PendingPackets(0x0041))
	}
	if s.HCI.pendingPkt != 3 {
		t.Errorf("pendingPkt = %d; want 3", s.HCI.pendingPkt)
	}
}

func TestDisconnectionReleasesBuffers(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	s.HCI.addConn(0x0040)
	s.HCI.addConn(0x0041)
	s.HCI.conns[0].pending = 3
	s.HCI.conns[1].pending = 2
	s.HCI.pendingPkt = 5

	pkt := event(EventDisconnComplete, 0x00, 0x40, 0x00, ReasonRemoteUserTerminated)
	if err := s.HCI.handleEventData(pkt[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if s.HCI.pendingPkt != 2 {
		t.Errorf("pendingPkt = %d; want 2", s.HCI.pendingPkt)
	}
	if s.HCI.findConn(0x0040) != nil {
		t.Error("the disconnected handle is still tracked")
	}
	if s.HCI.PendingPackets(0x0041) != 2 {
		t.Errorf("other connection pending = %d; want 2", s.HCI.PendingPackets(0x0041))
	}
}

func TestConnectionTableIsBounded(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	for i := 0; i < MaxConnections+2; i++ {
		s.HCI.addConn(uint16(0x40 + i))
	}
	if s.HCI.numConns != MaxConnections {
		t.Errorf("numConns = %d; want %d", s.HCI.numConns, MaxConnections)
	}
}
