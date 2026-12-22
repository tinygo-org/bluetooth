package hci

import (
	"bytes"
	"testing"
)

// notifyCharacteristic adds a characteristic with a CCCD, and returns the
// handles of its value and its CCCD.
func notifyCharacteristic(c *testCentral) (val, desc uint16) {
	val = addTestCharacteristic(c.s, CharacteristicHandler{})
	chars := c.s.ATT.localCharacteristics
	chars[len(chars)-1].Properties |= propertyNotify
	desc = c.s.ATT.AddLocalAttribute(AttributeTypeDescriptor, val-1, UUIDClientCharacteristicConfig.UUID(), 0, nil)

	return val, desc
}

func (c *testCentral) writeCCCD(desc uint16, v byte) {
	c.t.Helper()
	if got := c.att(OpWriteReq, byte(desc), byte(desc>>8), v, 0); !bytes.Equal(got, []byte{OpWriteResponse}) {
		c.t.Fatalf("CCCD write reply = %x; want a Write Response", got)
	}
}

func (c *testCentral) expectCCCD(desc uint16, want byte) {
	c.t.Helper()
	if got := c.att(OpReadReq, byte(desc), byte(desc>>8)); !bytes.Equal(got, []byte{OpReadResponse, want, 0}) {
		c.t.Fatalf("CCCD read reply = %x; want value %d", got, want)
	}
}

func (c *testCentral) expectNotifications(val uint16, want int) {
	c.t.Helper()
	c.f.tx = nil
	if err := c.s.ATT.SendNotification(val, []byte{1}); err != nil {
		c.t.Fatalf("SendNotification: %v", err)
	}
	if got := len(c.f.tx); got != want {
		c.t.Fatalf("sent %d notifications; want %d", got, want)
	}
	c.f.tx = nil
}

func (c *testCentral) reconnect() {
	c.t.Helper()
	c.poll(event(EventDisconnComplete, 0x00, byte(c.handle), byte(c.handle>>8), ReasonRemoteUserTerminated))
	c.connect(c.handle, 0x01)
}

// bondedStack makes a stack with a bond for the connected central.
func bondedStack(t *testing.T) *testCentral {
	c := newPairingStack(t, false, true)
	if err := c.s.HCI.SetBond(Bond{Address: testPeerAddress, LTK: [16]byte{1}}); err != nil {
		t.Fatal(err)
	}

	return c
}

func (c *testCentral) encryptWithBond() {
	c.t.Helper()
	ltk := [16]byte{1}
	c.expectLTK(c.ltkRequest(c.handle, 0, [8]byte{}), ltk[:])
	c.encrypt(0)
}

func TestCCCDIsPerConnection(t *testing.T) {
	c := newPairingStack(t, false, true)
	val, desc := notifyCharacteristic(c)
	c.expectCCCD(desc, 0)
	c.writeCCCD(desc, 1)

	const other = testConnHandle + 1
	if err := c.s.ATT.addConnection(other); err != nil {
		t.Fatal(err)
	}
	if got := c.s.ATT.cccd(other, val); got != 0 {
		t.Errorf("CCCD of the other connection = %d; want 0", got)
	}
	c.expectNotifications(val, 1)

	c.s.ATT.setCCCD(other, val, cccdNotify)
	c.expectNotifications(val, 2)

	c.writeCCCD(desc, 0)
	c.expectNotifications(val, 1)
}

func TestCCCDWithoutBondIsForgotten(t *testing.T) {
	c := newPairingStack(t, false, true)
	val, desc := notifyCharacteristic(c)
	c.writeCCCD(desc, 1)
	c.reconnect()
	c.expectCCCD(desc, 0)
	c.expectNotifications(val, 0)
}

func TestCCCDIsKeptWithBond(t *testing.T) {
	c := bondedStack(t)
	val, desc := notifyCharacteristic(c)
	c.encryptWithBond()
	c.writeCCCD(desc, 1)

	c.reconnect()
	c.expectNotifications(val, 0)
	c.encryptWithBond()
	c.expectCCCD(desc, 1)
	c.expectNotifications(val, 1)

	// The last value counts, also when it turns notifications off.
	c.writeCCCD(desc, 0)
	c.reconnect()
	c.encryptWithBond()
	c.expectCCCD(desc, 0)
}

func TestCCCDAfterPairing(t *testing.T) {
	c, ltk := lescUntilDHKeyCheck(t, false)
	_, desc := notifyCharacteristic(c)
	c.writeCCCD(desc, 1)
	c.expectLTK(c.ltkRequest(c.handle, 0, [8]byte{}), ltk[:])
	c.encrypt(0)

	c.reconnect()
	c.expectLTK(c.ltkRequest(c.handle, 0, [8]byte{}), ltk[:])
	c.encrypt(0)
	c.expectCCCD(desc, 1)
}

func TestCCCDWrittenBeforeEncryptionStays(t *testing.T) {
	c := bondedStack(t)
	_, desc := notifyCharacteristic(c)
	c.encryptWithBond()
	c.writeCCCD(desc, 1)

	c.reconnect()
	c.writeCCCD(desc, 0)
	c.encryptWithBond()
	c.expectCCCD(desc, 0)
}

// A peer with the address of the bonded one, but not its key, must not read or
// change the saved values.
func TestCCCDNeedsTheBondKey(t *testing.T) {
	c := bondedStack(t)
	val, desc := notifyCharacteristic(c)
	c.encryptWithBond()
	c.writeCCCD(desc, 1)

	c.reconnect()
	c.writeCCCD(desc, 0)
	c.reconnect()
	c.ltkRequest(c.handle, 0, [8]byte{})
	c.encrypt(0x06)
	c.expectNotifications(val, 0)
	c.writeCCCD(desc, 0)

	c.reconnect()
	c.encryptWithBond()
	c.expectCCCD(desc, 1)
}

func TestCCCDIsForgottenWithTheBond(t *testing.T) {
	c := bondedStack(t)
	_, desc := notifyCharacteristic(c)
	c.encryptWithBond()
	c.writeCCCD(desc, 1)

	c.s.HCI.RemoveBond()
	c.reconnect()
	if err := c.s.HCI.SetBond(Bond{Address: testPeerAddress, LTK: [16]byte{1}}); err != nil {
		t.Fatal(err)
	}
	c.encryptWithBond()
	c.expectCCCD(desc, 0)
}
