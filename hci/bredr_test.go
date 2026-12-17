package hci

import (
	"bytes"
	"testing"
)

const testBREDRHandle = 0x000b

// bredrConnComplete is a BR/EDR Connection Complete event.
func bredrConnComplete(status uint8, handle uint16, linkType uint8) []byte {
	return event(EventConnComplete, status, byte(handle), byte(handle>>8),
		0x01, 0x02, 0x03, 0x04, 0x05, 0x06, linkType, 0x00)
}

// recordEvents makes the stack keep the events it hands to the event handler.
func recordEvents(s *Stack) *[][]byte {
	var got [][]byte
	s.HCI.SetEventHandler(func(evt uint8, params []byte) (bool, error) {
		got = append(got, append([]byte{evt}, params...))
		return true, nil
	})

	return &got
}

func TestBREDRConnectionComplete(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	got := recordEvents(s)

	pkt := bredrConnComplete(0, testBREDRHandle, linkTypeACL)
	if err := s.HCI.handleEventData(pkt[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if !s.HCI.isBREDR(testBREDRHandle) {
		t.Error("the BR/EDR connection is not tracked")
	}
	if _, ok := s.HCI.NextConnectionEvent(); ok {
		t.Error("a BR/EDR connection was queued as an LE one")
	}
	if len(*got) != 1 || !bytes.Equal((*got)[0], append([]byte{EventConnComplete}, pkt[3:]...)) {
		t.Errorf("handler got %#v; want the event", *got)
	}
}

func TestBREDRConnectionCompleteOtherLinks(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   uint8
		linkType uint8
	}{
		{"failed", 0x04, linkTypeACL},
		{"SCO", 0, 0x00},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStack(&fakeTransport{})
			got := recordEvents(s)

			pkt := bredrConnComplete(tc.status, testBREDRHandle, tc.linkType)
			if err := s.HCI.handleEventData(pkt[1:]); err != nil {
				t.Fatalf("handleEventData: %v", err)
			}
			if s.HCI.findConn(testBREDRHandle) != nil {
				t.Error("the link is tracked")
			}
			if len(*got) != 1 {
				t.Errorf("handler got %d events; want 1", len(*got))
			}
		})
	}
}

func TestBREDRConnectionCompleteTooShort(t *testing.T) {
	s := newTestStack(&fakeTransport{})

	pkt := bredrConnComplete(0, testBREDRHandle, linkTypeACL)
	if err := s.HCI.handleEventData(pkt[1 : len(pkt)-1]); err != ErrInvalidPacket {
		t.Errorf("handleEventData = %v; want ErrInvalidPacket", err)
	}
}

func TestBREDRConnectionTableFull(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)
	got := recordEvents(s)
	for i := 0; i < MaxConnections; i++ {
		s.HCI.addConn(uint16(0x40 + i))
	}

	pkt := bredrConnComplete(0, testBREDRHandle, linkTypeACL)
	if err := s.HCI.handleEventData(pkt[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if len(*got) != 1 || (*got)[0][1] != StatusConnectionLimitExceeded {
		t.Fatalf("handler got %#v; want a failed connection", *got)
	}
	wantCommand(t, f, 0, OpCode(OGFLinkCtl, OCFDisconnect), testBREDRHandle, 0x00, ReasonLowResources)

	// The disconnection of the dropped link is not an LE one.
	pkt = event(EventDisconnComplete, 0x00, testBREDRHandle, 0x00, ReasonLowResources)
	if err := s.HCI.handleEventData(pkt[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if _, ok := s.HCI.NextConnectionEvent(); ok {
		t.Error("the dropped link was queued as an LE disconnection")
	}
	if len(*got) != 2 {
		t.Errorf("handler got %d events; want 2", len(*got))
	}
}

func TestBREDRDisconnection(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)
	got := recordEvents(s)
	s.HCI.addBREDRConn(testBREDRHandle)

	pkt := event(EventDisconnComplete, 0x00, testBREDRHandle, 0x00, ReasonRemoteUserTerminated)
	if err := s.HCI.handleEventData(pkt[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if s.HCI.findConn(testBREDRHandle) != nil {
		t.Error("the disconnected handle is still tracked")
	}
	if _, ok := s.HCI.NextConnectionEvent(); ok {
		t.Error("a BR/EDR disconnection was queued as an LE one")
	}
	if len(*got) != 1 {
		t.Errorf("handler got %d events; want 1", len(*got))
	}
	if len(f.tx) != 0 {
		t.Errorf("sent %d commands; want none, advertising is for LE links", len(f.tx))
	}
}

func TestBREDREncryptionChange(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	got := recordEvents(s)
	s.HCI.addBREDRConn(testBREDRHandle)
	s.HCI.addConn(testConnHandle)

	for _, h := range []uint16{testBREDRHandle, testConnHandle} {
		pkt := event(EventEncryptionChange, 0x00, byte(h), byte(h>>8), 0x01)
		if err := s.HCI.handleEventData(pkt[1:]); err != nil {
			t.Fatalf("handleEventData: %v", err)
		}
	}
	if len(*got) != 1 || (*got)[0][2] != testBREDRHandle {
		t.Errorf("handler got %#v; want only the BR/EDR one", *got)
	}
}

func TestBREDRACLDataGoesToTheHandler(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	s.HCI.addBREDRConn(testBREDRHandle)

	type frag struct {
		handle uint16
		start  bool
		data   []byte
	}
	var got []frag
	s.HCI.SetClassicACLHandler(func(handle uint16, start bool, data []byte) error {
		got = append(got, frag{handle, start, append([]byte(nil), data...)})
		return nil
	})

	// A PDU too big for the LE reassembly buffer.
	pdu := l2capPDU(0x0040, testData(600))
	frags := [][]byte{
		aclFragment(testBREDRHandle, aclStart, pdu[:253]),
		aclFragment(testBREDRHandle, aclContinuing, pdu[253:506]),
		aclFragment(testBREDRHandle, aclContinuing, pdu[506:]),
	}
	for _, p := range frags {
		if err := s.HCI.handleACLData(p[1:]); err != nil {
			t.Fatalf("handleACLData: %v", err)
		}
	}

	if len(got) != 3 {
		t.Fatalf("handler got %d fragments; want 3", len(got))
	}
	var all []byte
	for i, g := range got {
		if g.handle != testBREDRHandle || g.start != (i == 0) {
			t.Errorf("fragment %d = handle %#x start %v", i, g.handle, g.start)
		}
		all = append(all, g.data...)
	}
	if !bytes.Equal(all, pdu) {
		t.Error("the fragments do not add up to the PDU")
	}
}

func TestBREDRACLDataWithoutAHandler(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	s.HCI.addBREDRConn(testBREDRHandle)

	p := aclFragment(testBREDRHandle, aclStart, l2capPDU(0x0001, testData(8)))
	if err := s.HCI.handleACLData(p[1:]); err != nil {
		t.Errorf("handleACLData = %v; want nil", err)
	}
}

func TestReadBufferSize(t *testing.T) {
	opcode := OpCode(OGFInfoParam, OCFReadBufferSize)

	// ACL length 1021, SCO length 64, 8 ACL packets, 0 SCO packets.
	s, _ := answering(opcode, 0xfd, 0x03, 0x40, 0x08, 0x00, 0x00, 0x00)
	if err := s.HCI.ReadBufferSize(); err != nil {
		t.Fatalf("ReadBufferSize: %v", err)
	}
	if s.HCI.brACLLen != 251 || s.HCI.brMaxPkt != 8 {
		t.Errorf("BR/EDR buffers = %d x %d; want 8 x 251", s.HCI.brMaxPkt, s.HCI.brACLLen)
	}
	if s.HCI.maxPkt != 0 {
		t.Errorf("LE maxPkt = %d; want it untouched", s.HCI.maxPkt)
	}

	s, _ = answering(opcode, 0xfd, 0x03)
	if err := s.HCI.ReadBufferSize(); err != ErrInvalidPacket {
		t.Errorf("ReadBufferSize = %v; want ErrInvalidPacket", err)
	}
}

func TestBREDRUsesItsOwnBuffers(t *testing.T) {
	f := &fakeTransport{}
	s := newTestStack(f)
	s.HCI.setBufferSize(27, 1)
	s.HCI.setBREDRBufferSize(100, 2)
	s.HCI.addConn(testConnHandle)
	s.HCI.addBREDRConn(testBREDRHandle)

	// The LE buffer is in use, but BR/EDR has its own.
	s.HCI.pendingPkt = 1
	if err := s.HCI.SendACLPacket(testBREDRHandle, 0x0040, testData(150)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if len(f.tx) != 2 || len(f.tx[0]) != 5+100 {
		t.Fatalf("wrote %d fragments; want 2 of up to 100 bytes", len(f.tx))
	}
	if s.HCI.brPendingPkt != 2 || s.HCI.pendingPkt != 1 {
		t.Errorf("pending = %d BR/EDR, %d LE; want 2, 1", s.HCI.brPendingPkt, s.HCI.pendingPkt)
	}

	// Both pools are full now.
	if err := s.HCI.SendACLPacket(testBREDRHandle, 0x0040, testData(1)); err != ErrTimeout {
		t.Errorf("SendACLPacket = %v; want ErrTimeout", err)
	}

	pkt := numCompleted(testBREDRHandle, 2)
	if err := s.HCI.handleEventData(pkt[1:]); err != nil {
		t.Fatalf("handleEventData: %v", err)
	}
	if s.HCI.brPendingPkt != 0 || s.HCI.pendingPkt != 1 {
		t.Errorf("pending = %d BR/EDR, %d LE; want 0, 1", s.HCI.brPendingPkt, s.HCI.pendingPkt)
	}
}

func TestBREDRSharesTheLEBuffers(t *testing.T) {
	le := OpCode(OGFLECtrl, OCFLEReadBufferSize)
	shared := OpCode(OGFInfoParam, OCFReadBufferSize)
	f := &fakeTransport{replies: [][]byte{
		commandComplete(le, 0, 0x00, 0x00, 0x00),
		commandComplete(shared, 0, 0x40, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00),
	}}
	s := newTestStack(f)
	if err := s.HCI.ReadLEBufferSize(); err != nil {
		t.Fatalf("ReadLEBufferSize: %v", err)
	}
	s.HCI.addBREDRConn(testBREDRHandle)

	if err := s.HCI.SendACLPacket(testBREDRHandle, 0x0040, testData(10)); err != nil {
		t.Fatalf("SendACLPacket: %v", err)
	}
	if s.HCI.pendingPkt != 1 || s.HCI.brPendingPkt != 0 {
		t.Errorf("pending = %d shared, %d BR/EDR; want 1, 0", s.HCI.pendingPkt, s.HCI.brPendingPkt)
	}
}

func TestHostBufferSize(t *testing.T) {
	opcode := OpCode(OGFHostCtl, OCFHostBufferSize)

	s, f := answering(opcode)
	if err := s.HCI.HostBufferSize(4); err != nil {
		t.Fatalf("HostBufferSize: %v", err)
	}
	wantCommand(t, f, 0, opcode, byte(MaxACLRxLength), byte(MaxACLRxLength>>8), 0xff, 4, 0, 1, 0)

	f = &fakeTransport{replies: [][]byte{commandComplete(opcode, 0x12)}}
	s = newTestStack(f)
	if err := s.HCI.HostBufferSize(4); err != ErrCommandFailed {
		t.Errorf("HostBufferSize = %v; want ErrCommandFailed", err)
	}
}

func TestCommandReturnsStatusAndParameters(t *testing.T) {
	opcode := OpCode(OGFStatusParam, OCFReadRSSI)

	s, f := answering(opcode, 0x0b, 0x00, 0xf6)
	var resp [3]byte
	status, n, err := s.HCI.Command(opcode, []byte{0x0b, 0x00}, resp[:])
	if err != nil || status != 0 || n != 3 || resp[2] != 0xf6 {
		t.Errorf("Command = %d, %d, %v, %x", status, n, err, resp)
	}
	wantCommand(t, f, 0, opcode, 0x0b, 0x00)

	f = &fakeTransport{replies: [][]byte{event(EventCmdStatus, 0x0c, 1, byte(opcode), byte(opcode>>8))}}
	s = newTestStack(f)
	if status, n, err := s.HCI.Command(opcode, nil, resp[:]); err != nil || status != 0x0c || n != 0 {
		t.Errorf("Command = %d, %d, %v; want status 0x0c", status, n, err)
	}
}

func TestSetMaxACLLength(t *testing.T) {
	s := newTestStack(&fakeTransport{})
	s.HCI.SetMaxACLLength(247)
	s.HCI.setBufferSize(251, 8)
	s.HCI.setBREDRBufferSize(1021, 8)
	if s.HCI.ACLDataLength() != 247 || s.HCI.BREDRDataLength() != 247 {
		t.Errorf("lengths = %d, %d; want 247", s.HCI.ACLDataLength(), s.HCI.BREDRDataLength())
	}

	s.HCI.SetMaxACLLength(1)
	s.HCI.setBufferSize(251, 8)
	if s.HCI.ACLDataLength() != minACLLength {
		t.Errorf("ACLDataLength = %d; want %d", s.HCI.ACLDataLength(), minACLLength)
	}
}

func TestHostBufferSizeTakesTheControllerLength(t *testing.T) {
	f := &fakeTransport{replies: [][]byte{
		// ACL length 1021, SCO length 64, 8 ACL packets, 0 SCO packets.
		commandComplete(OpCode(OGFInfoParam, OCFReadBufferSize), 0, 0xfd, 0x03, 0x40, 0x08, 0x00, 0x00, 0x00),
		commandComplete(OpCode(OGFHostCtl, OCFHostBufferSize), 0),
	}}
	s := newTestStack(f)
	if err := s.HCI.ReadBufferSize(); err != nil {
		t.Fatal(err)
	}
	if err := s.HCI.HostBufferSize(4); err != nil {
		t.Fatal(err)
	}
	wantCommand(t, f, 1, OpCode(OGFHostCtl, OCFHostBufferSize), 0xfd, 0x03, 0xff, 4, 0, 1, 0)

	// A packet with 858 bytes of data, as the CYW43439 sends, arrives whole.
	s.HCI.addBREDRConn(testBREDRHandle)
	var got []byte
	s.HCI.SetClassicACLHandler(func(handle uint16, start bool, data []byte) error {
		got = append(got, data...)
		return nil
	})
	pdu := l2capPDU(0x0040, testData(854))
	f.rx = append(f.rx, aclFragment(testBREDRHandle, aclStart, pdu))
	if err := s.HCI.Poll(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, pdu) {
		t.Fatalf("got %d bytes; want %d", len(got), len(pdu))
	}
}
