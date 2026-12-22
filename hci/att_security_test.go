package hci

import (
	"bytes"
	"testing"

	"tinygo.org/x/bluetooth/ble"
)

// securedCharacteristic adds a characteristic with the given security, and
// counts the writes to it.
func securedCharacteristic(c *testCentral, read, write uint8) (uint16, *int) {
	writes := new(int)
	val := addTestCharacteristic(c.s, CharacteristicHandler{
		ReadValue:  func() ([]byte, error) { return []byte{42}, nil },
		WriteValue: func(data []byte) (int, error) { *writes++; return len(data), nil },
	})
	c.s.ATT.SetSecurity(val, read, write)
	return val, writes
}

// att sends an ATT PDU and returns the reply.
func (c *testCentral) att(pdu ...byte) []byte {
	c.t.Helper()
	c.poll(attPacket(pdu...))
	var reply []byte
	if len(c.f.tx) > 0 {
		reply = sentPDU(c.t, c.f, len(c.f.tx)-1)
	}
	c.f.tx = nil
	return reply
}

func attError(opcode byte, hdl uint16, code ble.AttributeProtocolError) []byte {
	return []byte{OpError, opcode, byte(hdl), byte(hdl >> 8), byte(code)}
}

func TestATTReadSecurity(t *testing.T) {
	for _, tc := range []struct {
		name      string
		level     uint8
		bond      bool
		encrypted bool
		want      ble.AttributeProtocolError
	}{
		{"open", SecurityOpen, false, false, 0},
		{"no bond", SecurityEncrypted, false, false, ble.ErrAttInsufficientAuthentication},
		{"bond", SecurityEncrypted, true, false, ble.ErrAttInsufficientEncryption},
		{"encrypted", SecurityEncrypted, false, true, 0},
		{"authenticated", SecurityAuthenticated, true, true, ble.ErrAttInsufficientAuthentication},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newPairingStack(t, false, true)
			val, _ := securedCharacteristic(c, tc.level, SecurityOpen)
			if tc.bond {
				c.s.HCI.SetBond(Bond{Address: testPeerAddress})
			}
			if tc.encrypted {
				c.encrypt(0)
			}

			got := c.att(OpReadReq, byte(val), byte(val>>8))
			want := []byte{OpReadResponse, 42}
			if tc.want != 0 {
				want = attError(OpReadReq, val, tc.want)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("reply = %x; want %x", got, want)
			}
		})
	}
}

func TestATTWriteSecurity(t *testing.T) {
	c := newPairingStack(t, false, true)
	val, writes := securedCharacteristic(c, SecurityOpen, SecurityEncrypted)

	want := attError(OpWriteReq, val, ble.ErrAttInsufficientAuthentication)
	if got := c.att(OpWriteReq, byte(val), byte(val>>8), 1); !bytes.Equal(got, want) {
		t.Errorf("Write Request reply = %x; want %x", got, want)
	}
	if got := c.att(OpWriteCmd, byte(val), byte(val>>8), 1); got != nil {
		t.Errorf("Write Command reply = %x; want none", got)
	}
	if *writes != 0 {
		t.Fatalf("handler got %d writes on a link without encryption", *writes)
	}

	c.encrypt(0)
	if got := c.att(OpWriteReq, byte(val), byte(val>>8), 1); !bytes.Equal(got, []byte{OpWriteResponse}) {
		t.Errorf("Write Request reply = %x; want a Write Response", got)
	}
	c.att(OpWriteCmd, byte(val), byte(val>>8), 1)
	if *writes != 2 {
		t.Errorf("handler got %d writes on an encrypted link; want 2", *writes)
	}
}

func TestATTNotificationSecurity(t *testing.T) {
	for _, tc := range []struct {
		name      string
		level     uint8
		encrypted bool
		want      bool
	}{
		{"open", SecurityOpen, false, true},
		{"open on an encrypted link", SecurityOpen, true, true},
		{"not encrypted", SecurityEncrypted, false, false},
		{"encrypted", SecurityEncrypted, true, true},
		{"authenticated", SecurityAuthenticated, false, false},
		{"authenticated on an encrypted link", SecurityAuthenticated, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newPairingStack(t, false, true)
			val, _ := securedCharacteristic(c, tc.level, SecurityOpen)
			if tc.encrypted {
				c.encrypt(0)
			}
			c.s.ATT.setCCCD(c.handle, val, cccdNotify)
			c.f.tx = nil

			if err := c.s.ATT.SendNotification(val, []byte{42}); err != nil {
				t.Fatalf("SendNotification: %v", err)
			}
			if got := len(c.f.tx) != 0; got != tc.want {
				t.Fatalf("sent = %v; want %v", got, tc.want)
			}
			if !tc.want {
				return
			}
			want := []byte{OpHandleNotify, byte(val), byte(val >> 8), 42}
			if got := sentPDU(t, c.f, 0); !bytes.Equal(got, want) {
				t.Errorf("sent %x; want %x", got, want)
			}
		})
	}
}
