package hci

import (
	"testing"
)

var (
	testIRK      = [16]byte{0x9b, 0x7d, 0x39, 0x0a, 0xa6, 0x10, 0x10, 0x34, 0x05, 0xad, 0xc8, 0x57, 0xa3, 0x34, 0x02, 0xec}
	testIdentity = [6]byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66}
)

// privateAddress makes a resolvable private address in wire order.
func privateAddress(irk [16]byte, prand [3]byte) (addr [6]byte) {
	var c smpCrypto
	var k [16]byte
	swap(k[:], irk[:])
	prand[0] = prand[0]&0x3f | 0x40
	hash := c.ah(&k, prand)
	swap(addr[0:3], hash[:])
	swap(addr[3:6], prand[:])
	return addr
}

// connectAs reconnects the central with a random address.
func (c *testCentral) connectAs(addr [6]byte) {
	c.t.Helper()
	c.poll(event(EventDisconnComplete, 0x00, byte(c.handle), byte(c.handle>>8), ReasonRemoteUserTerminated))
	p := []byte{0, byte(c.handle), byte(c.handle >> 8), 0x01, 0x01}
	p = append(p, addr[:]...)
	c.poll(leEvent(LEMetaConnComplete, append(p, 0x18, 0, 0, 0, 0xc8, 0, 0)...))
	c.f.tx = nil
}

// legacyWithIdentity pairs up to the identity of the central, and returns the
// LTK, EDIV and Rand of the stack.
func legacyWithIdentity(t *testing.T) (*testCentral, []byte, uint16, [8]byte) {
	c := newPairingStack(t, false, true)
	pdus := c.send(smpPairingRequest, smpIONoInputNoOutput, 0, smpAuthBonding, 16, 0x0f, 0x0f)
	c.expect(pdus, smpPairingResponse)
	if pdus[0][5] != smpKeyDistID {
		t.Fatalf("Pairing Response = %x; want the initiator to send IdKey", pdus[0])
	}
	swap(c.preq[:], []byte{smpPairingRequest, smpIONoInputNoOutput, 0, smpAuthBonding, 16, 0x0f, 0x0f})
	swap(c.pres[:], pdus[0])
	swap(c.ia[:], testPeerAddress[:])

	var tk [16]byte
	mRand := c.random()
	mconfirm := c.crypto.c1(&tk, &mRand, &c.preq, &c.pres, 0, 0, &c.ia, &c.ra)
	c.expect(c.send(valuePDU(smpPairingConfirm, &mconfirm)...), smpPairingConfirm)
	c.expect(c.send(valuePDU(smpPairingRandom, &mRand)...), smpPairingRandom)
	c.ltkRequest(c.handle, 0, [8]byte{})
	c.encrypt(0)
	pdus, _ = c.sent()
	c.expect(pdus, smpEncryptionInformation, smpCentralIdentification)
	if c.s.HCI.Bond() != nil {
		t.Fatal("stored a bond before the identity")
	}

	return c, pdus[0][1:], uint16(pdus[1][1]) | uint16(pdus[1][2])<<8, [8]byte(pdus[1][3:])
}

func (c *testCentral) sendIdentity(irk [16]byte) {
	c.t.Helper()
	c.expect(c.send(append([]byte{smpIdentityInformation}, irk[:]...)...))
	c.expect(c.send(append([]byte{smpIdentityAddress, 0}, testIdentity[:]...)...))
}

func TestSMPIdentity(t *testing.T) {
	c, ltk, ediv, rnd := legacyWithIdentity(t)
	c.sendIdentity(testIRK)
	if ev := c.result(); ev.Reason != 0 || !ev.IsBonded() {
		t.Fatalf("result = %+v; want a bond", ev)
	}
	b := c.s.HCI.Bond()
	if b == nil || b.Address != testIdentity || b.IRK != testIRK {
		t.Fatalf("Bond = %+v; want the identity", b)
	}

	_, desc := notifyCharacteristic(c)
	c.writeCCCD(desc, 1)

	// Each reconnect has a new private address.
	for i := range byte(3) {
		c.connectAs(privateAddress(testIRK, [3]byte{i, 2, 3}))
		if !c.s.HCI.Bonded(c.handle) {
			t.Fatal("the bonded peer was not found by its private address")
		}
		c.expectLTK(c.ltkRequest(c.handle, ediv, rnd), ltk)
		c.encrypt(0)
		c.expectCCCD(desc, 1)
	}

	// Another device is not the bonded peer.
	other := testIRK
	other[0]++
	for _, addr := range [][6]byte{
		privateAddress(other, [3]byte{1, 2, 3}),
		{1, 2, 3, 4, 5, 0xc6}, // static random
		testIdentity,          // the identity address, but as a random address
	} {
		c.connectAs(addr)
		if c.s.HCI.Bonded(c.handle) {
			t.Errorf("%x is taken for the bonded peer", addr)
		}
		c.expectNegativeReply(c.ltkRequest(c.handle, ediv, rnd))
	}
}

func TestSMPIdentityWithoutIRK(t *testing.T) {
	c, _, _, _ := legacyWithIdentity(t)
	c.sendIdentity([16]byte{})
	c.connectAs(privateAddress([16]byte{}, [3]byte{1, 2, 3}))
	if c.s.HCI.Bonded(c.handle) {
		t.Error("a zero IRK resolved an address")
	}
}

func TestSMPIdentityOutOfOrder(t *testing.T) {
	c, _, _, _ := legacyWithIdentity(t)
	c.expectFailed(c.send(append([]byte{smpIdentityAddress, 0}, testIdentity[:]...)...), smpReasonUnspecified)
	if c.s.HCI.Bond() != nil {
		t.Error("stored a bond")
	}
}

func TestSMPIdentityNeverComes(t *testing.T) {
	c, _, _, _ := legacyWithIdentity(t)
	c.reconnect()
	if ev := c.result(); ev.Reason != smpReasonUnspecified {
		t.Errorf("result = %+v; want a failure", ev)
	}
	if c.s.HCI.Bond() != nil {
		t.Error("stored a bond")
	}
}
