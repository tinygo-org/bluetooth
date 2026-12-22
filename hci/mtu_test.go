package hci

import (
	"bytes"
	"encoding/binary"
	"testing"

	"tinygo.org/x/bluetooth/ble"
)

func TestATTMTUIsPerConnection(t *testing.T) {
	const other = testConnHandle + 1
	s, _ := newTestATT(t)
	if err := s.ATT.addConnection(other); err != nil {
		t.Fatal(err)
	}

	if err := s.ATT.handleData(testConnHandle, []byte{OpMTUReq, 0xf7, 0x00}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if got := s.ATT.MTU(testConnHandle); got != 247 {
		t.Errorf("MTU of the exchanged connection = %d; want 247", got)
	}
	if got := s.ATT.MTU(other); got != DefaultMTU {
		t.Errorf("MTU of the other connection = %d; want %d", got, DefaultMTU)
	}
}

func TestATTMTUNeverBelowTheDefault(t *testing.T) {
	s, _ := newTestATT(t)

	if err := s.ATT.handleData(testConnHandle, []byte{OpMTUResponse, 0x10, 0x00}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if got := s.ATT.MTU(testConnHandle); got != DefaultMTU {
		t.Errorf("MTU = %d; want %d", got, DefaultMTU)
	}
}

func TestATTMTUResponseIsClampedToTheMaximum(t *testing.T) {
	s, _ := pendingATT(t)

	if err := s.ATT.handleData(testConnHandle, []byte{OpMTUResponse, 0x00, 0x02}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if got := s.ATT.MTU(testConnHandle); got != MaximumMTU {
		t.Errorf("MTU = %d; want %d", got, MaximumMTU)
	}
}

// longValueStack has one characteristic with a 500 byte value.
func longValueStack(t *testing.T) (*Stack, *fakeTransport, uint16, []byte) {
	t.Helper()

	s, f := newTestATT(t)
	s.HCI.setBufferSize(251, 0)
	value := testData(500)
	valueHandle := addTestCharacteristic(s, CharacteristicHandler{
		ReadValue: func() ([]byte, error) { return value, nil },
	})

	return s, f, valueHandle, value
}

func TestATTReadIsCutToTheMTU(t *testing.T) {
	s, f, valueHandle, value := longValueStack(t)

	read := []byte{OpReadReq, byte(valueHandle), byte(valueHandle >> 8)}
	if err := s.ATT.handleData(testConnHandle, read); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if got := sentPDU(t, f, 0); !bytes.Equal(got[1:], value[:DefaultMTU-1]) {
		t.Errorf("read response has %d bytes of value; want %d", len(got)-1, DefaultMTU-1)
	}

	// After an exchange to 247 the same read carries 246 bytes.
	f.tx = nil
	if err := s.ATT.handleData(testConnHandle, []byte{OpMTUReq, 0xf7, 0x00}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if err := s.ATT.handleData(testConnHandle, read); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	if got := sentPDU(t, f, 1); !bytes.Equal(got[1:], value[:246]) {
		t.Errorf("read response has %d bytes of value; want 246", len(got)-1)
	}
}

func TestATTReadBlobReadsTheWholeValue(t *testing.T) {
	s, f, valueHandle, value := longValueStack(t)
	if err := s.ATT.handleData(testConnHandle, []byte{OpMTUReq, 0xf7, 0x00}); err != nil {
		t.Fatalf("handleData: %v", err)
	}

	// A long read, the way a client does it: Read, then Read Blob from the
	// offset reached until a response is shorter than the MTU less 1.
	got := []byte{}
	req := []byte{OpReadReq, byte(valueHandle), byte(valueHandle >> 8)}
	for i := 1; ; i++ {
		if err := s.ATT.handleData(testConnHandle, req); err != nil {
			t.Fatalf("handleData: %v", err)
		}
		rsp := sentPDU(t, f, i)
		if want := req[0] + 1; rsp[0] != want {
			t.Fatalf("response opcode = %#x; want %#x", rsp[0], want)
		}
		got = append(got, rsp[1:]...)
		if len(rsp)-1 < 246 {
			break
		}

		req = []byte{OpReadBlobReq, byte(valueHandle), byte(valueHandle >> 8), 0, 0}
		binary.LittleEndian.PutUint16(req[3:], uint16(len(got)))
	}

	if !bytes.Equal(got, value) {
		t.Errorf("long read returned %d bytes; want %d", len(got), len(value))
	}
}

func TestATTReadBlobPastTheEnd(t *testing.T) {
	s, f, valueHandle, _ := longValueStack(t)

	req := []byte{OpReadBlobReq, byte(valueHandle), byte(valueHandle >> 8), 0xf5, 0x01}
	if err := s.ATT.handleData(testConnHandle, req); err != nil {
		t.Fatalf("handleData: %v", err)
	}

	got := sentPDU(t, f, 0)
	if got[0] != OpError || got[1] != OpReadBlobReq || ble.AttributeProtocolError(got[4]) != ble.ErrAttInvalidOffset {
		t.Errorf("response = %#v; want an Invalid Offset error", got)
	}
}

func TestATTWriteLongerThanTheMTUIsRefused(t *testing.T) {
	s, f := newTestATT(t)

	if err := s.ATT.WriteCmd(testConnHandle, 0x0003, make([]byte, DefaultMTU-2)); err != ErrATTValueTooLong {
		t.Errorf("WriteCmd = %v; want ErrATTValueTooLong", err)
	}
	if len(f.tx) != 0 {
		t.Error("a write too long for the MTU was sent")
	}

	if err := s.ATT.WriteCmd(testConnHandle, 0x0003, make([]byte, DefaultMTU-3)); err != nil {
		t.Errorf("WriteCmd at the MTU = %v; want nil", err)
	}
}

func TestATTNotificationIsCutPerConnection(t *testing.T) {
	const other = testConnHandle + 1
	s, f := newTestATT(t)
	if err := s.ATT.addConnection(other); err != nil {
		t.Fatal(err)
	}
	if err := s.ATT.handleData(other, []byte{OpMTUReq, 0x40, 0x00}); err != nil {
		t.Fatalf("handleData: %v", err)
	}
	s.HCI.setBufferSize(251, 0)
	s.ATT.setCCCD(testConnHandle, 0x0003, cccdNotify)
	s.ATT.setCCCD(other, 0x0003, cccdNotify)
	f.tx = nil

	if err := s.ATT.SendNotification(0x0003, testData(100)); err != nil {
		t.Fatalf("SendNotification: %v", err)
	}
	if len(f.tx) != 2 {
		t.Fatalf("sent %d notifications; want 2", len(f.tx))
	}

	// The first connection is at the default MTU and the second at 64.
	if n := len(sentPDU(t, f, 0)); n != DefaultMTU {
		t.Errorf("first notification is %d bytes; want %d", n, DefaultMTU)
	}

	if n := len(sentPDU(t, f, 1)); n != 0x40 {
		t.Errorf("second notification is %d bytes; want 64", n)
	}
}
