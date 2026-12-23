package hci

import (
	"bytes"
	"encoding/binary"
	"io"
	mrand "math/rand/v2"
	"testing"
	"time"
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

// testCentral is the initiator side of a pairing, with the stack under test as
// the responder.
type testCentral struct {
	t      *testing.T
	s      *Stack
	f      *fakeTransport
	handle uint16
	crypto smpCrypto
	keys   smpKeys
	rand   io.Reader

	preq, pres [7]byte
	ia, ra     [6]byte
}

// testPeerAddress is the central address in connComplete, in wire order.
var testPeerAddress = [6]byte{6, 5, 4, 3, 2, 1}

// newPairingStack makes a stack with pairing on and a central connected to it
// on testConnHandle.
func newPairingStack(t *testing.T, lesc, bonding bool) *testCentral {
	t.Helper()

	f := &fakeTransport{}
	s := newTestStack(f)
	if err := s.HCI.enablePairing(lesc, bonding, mrand.NewChaCha8([32]byte{1})); err != nil {
		t.Fatalf("enablePairing: %v", err)
	}

	c := &testCentral{t: t, s: s, f: f, handle: testConnHandle, rand: mrand.NewChaCha8([32]byte{2})}
	c.connect(testConnHandle, 0x01)
	if err := c.keys.generate(c.rand); err != nil {
		t.Fatal(err)
	}

	return c
}

// connect polls a connection complete event, and drops what the stack sends
// for it.
func (c *testCentral) connect(handle uint16, role uint8) {
	c.t.Helper()
	c.poll(connComplete(0, handle, role))
	c.f.tx = nil
}

func (c *testCentral) poll(pkts ...[]byte) {
	c.t.Helper()
	c.f.rx = append(c.f.rx, pkts...)
	if err := c.s.HCI.Poll(); err != nil {
		c.t.Fatalf("Poll: %v", err)
	}
}

// sent takes the packets the stack wrote, and returns the SMP PDUs and the
// commands. It joins ACL fragments.
func (c *testCentral) sent() (pdus, cmds [][]byte) {
	c.t.Helper()

	var acl []byte
	for _, p := range c.f.tx {
		switch p[0] {
		case PacketCommand:
			cmds = append(cmds, p[1:])
		case PacketACLData:
			if binary.LittleEndian.Uint16(p[1:])&aclContinuing == 0 {
				acl = nil
			}
			acl = append(acl, p[5:]...)
			if len(acl) >= 4 && len(acl) == 4+int(binary.LittleEndian.Uint16(acl)) {
				if binary.LittleEndian.Uint16(acl[2:]) == CIDSecurity {
					pdus = append(pdus, acl[4:])
				}
				acl = nil
			}
		}
	}
	c.f.tx = nil

	return pdus, cmds
}

// send gives the stack one SMP PDU and returns the PDUs it sent back.
func (c *testCentral) send(pdu ...byte) [][]byte {
	c.t.Helper()
	c.poll(aclPacket(c.handle, CIDSecurity, pdu))
	pdus, _ := c.sent()
	return pdus
}

// expect checks that the stack sent PDUs with these codes.
func (c *testCentral) expect(pdus [][]byte, codes ...byte) {
	c.t.Helper()
	if len(pdus) != len(codes) {
		c.t.Fatalf("got %d PDUs %x; want codes %x", len(pdus), pdus, codes)
	}
	for i, p := range pdus {
		if p[0] != codes[i] {
			c.t.Fatalf("PDU %d = %x; want code %#x", i, p, codes[i])
		}
	}
}

func (c *testCentral) expectFailed(pdus [][]byte, reason byte) {
	c.t.Helper()
	c.expect(pdus, smpPairingFailed)
	if len(pdus[0]) != 2 || pdus[0][1] != reason {
		c.t.Fatalf("Pairing Failed = %x; want reason %#x", pdus[0], reason)
	}
}

// pair sends a Pairing Request and checks the Pairing Response.
func (c *testCentral) pair(authReq, respKeys byte) []byte {
	c.t.Helper()
	req := []byte{smpPairingRequest, smpIONoInputNoOutput, 0, authReq, 16, 0, respKeys}
	pdus := c.send(req...)
	c.expect(pdus, smpPairingResponse)
	swap(c.preq[:], req)
	swap(c.pres[:], pdus[0])
	swap(c.ia[:], testPeerAddress[:])
	return pdus[0]
}

// value reads a 128 bit value from a PDU in spec order.
func value(pdu []byte) (v [16]byte) {
	swap(v[:], pdu[1:17])
	return v
}

// valuePDU makes a PDU with a 128 bit value in spec order.
func valuePDU(code byte, v *[16]byte) []byte {
	pdu := make([]byte, 17)
	pdu[0] = code
	swap(pdu[1:], v[:])
	return pdu
}

func (c *testCentral) publicKeyPDU() []byte {
	pdu := make([]byte, 65)
	pdu[0] = smpPairingPublicKey
	swap(pdu[1:33], c.keys.public[0:32])
	swap(pdu[33:65], c.keys.public[32:64])
	return pdu
}

func (c *testCentral) random() (v [16]byte) {
	io.ReadFull(c.rand, v[:])
	return v
}

// ltkRequest polls an LE Long Term Key Request and returns the command the
// stack sent for it.
func (c *testCentral) ltkRequest(handle, ediv uint16, rnd [8]byte) []byte {
	c.t.Helper()
	params := []byte{byte(handle), byte(handle >> 8)}
	params = append(params, rnd[:]...)
	params = append(params, byte(ediv), byte(ediv>>8))
	c.poll(leEvent(LEMetaLongTermKeyRequest, params...))
	_, cmds := c.sent()
	if len(cmds) != 1 {
		c.t.Fatalf("sent %d commands; want 1", len(cmds))
	}
	return cmds[0]
}

func (c *testCentral) expectLTK(cmd []byte, ltk []byte) {
	c.t.Helper()
	op := OGFLECtrl<<OGFCommandPos | leCommandLongTermKeyReply
	if got := binary.LittleEndian.Uint16(cmd); got != uint16(op) {
		c.t.Fatalf("opcode = %#x; want LTK Request Reply", got)
	}
	if !bytes.Equal(cmd[5:], ltk) {
		c.t.Fatalf("LTK = %x; want %x", cmd[5:], ltk)
	}
}

func (c *testCentral) expectNegativeReply(cmd []byte) {
	c.t.Helper()
	op := OGFLECtrl<<OGFCommandPos | leCommandLongTermKeyNegativeReply
	if got := binary.LittleEndian.Uint16(cmd); got != uint16(op) {
		c.t.Fatalf("opcode = %#x; want LTK Request Negative Reply", got)
	}
}

func (c *testCentral) encrypt(status byte) {
	c.t.Helper()
	c.poll(event(EventEncryptionChange, status, byte(c.handle), byte(c.handle>>8), 1))
}

// result takes the security events and returns the pairing result.
func (c *testCentral) result() *SecurityEvent {
	c.t.Helper()
	for {
		ev := c.s.HCI.NextSecurityEvent()
		if ev == nil {
			c.t.Fatal("no pairing result")
		}
		if ev.Kind == SecurityPairingComplete {
			return ev
		}
	}
}

func (c *testCentral) addresses() (a, b [7]byte) {
	copy(a[1:], c.ia[:])
	copy(b[1:], c.ra[:])
	return a, b
}

// lescUntilDHKeyCheck runs an LE Secure Connections pairing up to the DHKey
// Check from the central, and returns the LTK the central expects.
func lescUntilDHKeyCheck(t *testing.T, eaFirst bool) (*testCentral, [16]byte) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, smpKeyDistEnc)

	pdus := c.send(c.publicKeyPDU()...)
	c.expect(pdus, smpPairingPublicKey, smpPairingConfirm)
	var pkb [64]byte
	swap(pkb[0:32], pdus[0][1:33])
	swap(pkb[32:64], pdus[0][33:65])
	cb := value(pdus[1])

	na := c.random()
	pdus = c.send(valuePDU(smpPairingRandom, &na)...)
	c.expect(pdus, smpPairingRandom)
	nb := value(pdus[0])

	if got := c.crypto.f4((*[32]byte)(pkb[:32]), (*[32]byte)(c.keys.public[:32]), &nb, 0); got != cb {
		t.Fatalf("Cb = %x; want %x", cb, got)
	}

	dh, err := c.keys.dhKey(&pkb)
	if err != nil {
		t.Fatal(err)
	}
	a, b := c.addresses()
	macKey, ltk := c.crypto.f5(&dh, &na, &nb, &a, &b)
	var r [16]byte
	ioA, ioB := [3]byte(c.preq[3:6]), [3]byte(c.pres[3:6])
	ea := c.crypto.f6(&macKey, &na, &nb, &r, &ioA, &a, &b)
	wantEb := c.crypto.f6(&macKey, &nb, &na, &r, &ioB, &b, &a)

	if !eaFirst {
		if err := c.s.HCI.ProcessSecurity(); err != nil {
			t.Fatal(err)
		}
	}
	pdus = c.send(valuePDU(smpPairingDHKeyCheck, &ea)...)
	if eaFirst {
		c.expect(pdus)
		if err := c.s.HCI.ProcessSecurity(); err != nil {
			t.Fatal(err)
		}
		pdus, _ = c.sent()
	}
	c.expect(pdus, smpPairingDHKeyCheck)
	if eb := value(pdus[0]); eb != wantEb {
		t.Fatalf("Eb = %x; want %x", eb, wantEb)
	}

	var wire [16]byte
	swap(wire[:], ltk[:])
	return c, wire
}

func TestSMPLESCJustWorks(t *testing.T) {
	for _, eaFirst := range []bool{false, true} {
		c, ltk := lescUntilDHKeyCheck(t, eaFirst)

		c.expectLTK(c.ltkRequest(c.handle, 0, [8]byte{}), ltk[:])
		c.encrypt(0)
		if !c.s.HCI.Encrypted(c.handle) {
			t.Error("link is not encrypted")
		}
		if ev := c.result(); ev.Reason != 0 || !ev.IsBonded() || ev.Handle != c.handle {
			t.Fatalf("result = %+v; want a bond", ev)
		}

		// A reconnect encrypts with the bond.
		c.poll(event(EventDisconnComplete, 0x00, byte(c.handle), byte(c.handle>>8), ReasonRemoteUserTerminated))
		c.connect(0x41, 0x01)
		c.expectLTK(c.ltkRequest(0x41, 0, [8]byte{}), ltk[:])
	}
}

func TestSMPLESCWrongDHKeyCheck(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.send(c.publicKeyPDU()...)
	na := c.random()
	c.send(valuePDU(smpPairingRandom, &na)...)
	c.s.HCI.ProcessSecurity()

	bad := c.random()
	c.expectFailed(c.send(valuePDU(smpPairingDHKeyCheck, &bad)...), smpReasonDHKeyCheckFailed)
	if ev := c.result(); ev.Reason != smpReasonDHKeyCheckFailed {
		t.Errorf("result = %+v; want DHKey Check Failed", ev)
	}
	c.expectNegativeReply(c.ltkRequest(c.handle, 0, [8]byte{}))
}

func TestSMPLESCInvalidPublicKey(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)

	pdu := c.publicKeyPDU()
	pdu[40] ^= 1
	c.expect(c.send(pdu...), smpPairingPublicKey, smpPairingConfirm)
	if err := c.s.HCI.ProcessSecurity(); err != nil {
		t.Fatal(err)
	}
	pdus, _ := c.sent()
	c.expectFailed(pdus, smpReasonDHKeyCheckFailed)
}

func TestSMPLESCReflectedPublicKey(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.keys.public = c.s.HCI.smp.(*smp).keys.public
	c.expectFailed(c.send(c.publicKeyPDU()...), smpReasonInvalidParameters)
}

func TestSMPLegacyJustWorks(t *testing.T) {
	c := newPairingStack(t, false, true)
	res := c.pair(smpAuthBonding, smpKeyDistEnc)
	if res[3]&smpAuthSC != 0 || res[6] != smpKeyDistEnc {
		t.Fatalf("Pairing Response = %x; want legacy with EncKey", res)
	}

	var tk [16]byte
	mRand := c.random()
	mconfirm := c.crypto.c1(&tk, &mRand, &c.preq, &c.pres, 0, 0, &c.ia, &c.ra)
	pdus := c.send(valuePDU(smpPairingConfirm, &mconfirm)...)
	c.expect(pdus, smpPairingConfirm)
	sconfirm := value(pdus[0])

	pdus = c.send(valuePDU(smpPairingRandom, &mRand)...)
	c.expect(pdus, smpPairingRandom)
	srand := value(pdus[0])
	if got := c.crypto.c1(&tk, &srand, &c.preq, &c.pres, 0, 0, &c.ia, &c.ra); got != sconfirm {
		t.Fatalf("Sconfirm = %x; want %x", sconfirm, got)
	}

	stk := c.crypto.s1(&tk, &srand, &mRand)
	var wire [16]byte
	swap(wire[:], stk[:])
	c.expectLTK(c.ltkRequest(c.handle, 0, [8]byte{}), wire[:])

	c.encrypt(0)
	pdus, _ = c.sent()
	c.expect(pdus, smpEncryptionInformation, smpCentralIdentification)
	ltk := pdus[0][1:]
	ediv := binary.LittleEndian.Uint16(pdus[1][1:])
	rnd := [8]byte(pdus[1][3:])
	if ev := c.result(); ev.Reason != 0 || !ev.IsBonded() {
		t.Fatalf("result = %+v; want a bond", ev)
	}

	c.expectLTK(c.ltkRequest(c.handle, ediv, rnd), ltk)
	c.expectNegativeReply(c.ltkRequest(c.handle, ediv+1, rnd))

	b := c.s.HCI.Bond()
	if b == nil || b.Address != testPeerAddress || !bytes.Equal(b.LTK[:], ltk) {
		t.Errorf("Bond = %+v", b)
	}
	c.s.HCI.RemoveBond()
	c.expectNegativeReply(c.ltkRequest(c.handle, ediv, rnd))
}

func TestSMPLegacyWrongConfirm(t *testing.T) {
	c := newPairingStack(t, false, false)
	c.pair(0, 0)
	mconfirm := c.random()
	c.send(valuePDU(smpPairingConfirm, &mconfirm)...)
	mRand := c.random()
	c.expectFailed(c.send(valuePDU(smpPairingRandom, &mRand)...), smpReasonConfirmValueFailed)
}

func TestSMPLegacyWithoutBond(t *testing.T) {
	c := newPairingStack(t, true, true)

	// The central has no SC and asks for no keys.
	res := c.pair(0, smpKeyDistEnc)
	if res[6] != 0 {
		t.Fatalf("Pairing Response = %x; want no keys", res)
	}

	var tk [16]byte
	mRand := c.random()
	mconfirm := c.crypto.c1(&tk, &mRand, &c.preq, &c.pres, 0, 0, &c.ia, &c.ra)
	c.send(valuePDU(smpPairingConfirm, &mconfirm)...)
	c.send(valuePDU(smpPairingRandom, &mRand)...)
	c.ltkRequest(c.handle, 0, [8]byte{})
	c.encrypt(0)
	pdus, _ := c.sent()
	c.expect(pdus)
	if ev := c.result(); ev.Reason != 0 || ev.IsBonded() {
		t.Fatalf("result = %+v; want success without a bond", ev)
	}
	if c.s.HCI.Bond() != nil {
		t.Error("stored a bond")
	}
}

func TestSMPPairingRequestErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		req    []byte
		reason byte
	}{
		{"short", []byte{smpPairingRequest, 3, 0, 1, 16, 0}, smpReasonInvalidParameters},
		{"io capability", []byte{smpPairingRequest, 5, 0, 1, 16, 0, 0}, smpReasonInvalidParameters},
		{"small key", []byte{smpPairingRequest, 3, 0, 1, 6, 0, 0}, smpReasonEncryptionKeySize},
		{"large key", []byte{smpPairingRequest, 3, 0, 1, 17, 0, 0}, smpReasonEncryptionKeySize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newPairingStack(t, true, true)
			c.expectFailed(c.send(tc.req...), tc.reason)
		})
	}
}

func TestSMPRejectsCentralRole(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.handle = 0x41
	c.connect(0x41, 0x00)
	c.expectFailed(c.send(smpPairingRequest, 3, 0, 1, 16, 0, 0), smpReasonCommandNotSupported)
}

func TestSMPOnePairingAtATime(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)

	c.handle = 0x41
	c.connect(0x41, 0x01)
	c.expectFailed(c.send(smpPairingRequest, 3, 0, 1, 16, 0, 0), smpReasonUnspecified)

	// The first pairing goes on.
	c.handle = testConnHandle
	c.expect(c.send(c.publicKeyPDU()...), smpPairingPublicKey, smpPairingConfirm)
}

func TestSMPUnexpectedPDU(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	na := c.random()
	c.expectFailed(c.send(valuePDU(smpPairingRandom, &na)...), smpReasonUnspecified)
	if ev := c.result(); ev.Reason != smpReasonUnspecified {
		t.Errorf("result = %+v", ev)
	}

	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.expectFailed(c.send(0x20), smpReasonCommandNotSupported)
}

func TestSMPPeerFails(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.expect(c.send(smpPairingFailed, smpReasonPairingNotSupported))
	if ev := c.result(); ev.Reason != smpReasonPairingNotSupported {
		t.Errorf("result = %+v", ev)
	}
}

func TestSMPDisconnectEndsPairing(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.poll(event(EventDisconnComplete, 0x00, byte(c.handle), byte(c.handle>>8), ReasonRemoteUserTerminated))
	if ev := c.result(); ev.Reason != smpReasonUnspecified {
		t.Errorf("result = %+v", ev)
	}
}

func TestSMPTimeout(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.s.HCI.smp.(*smp).last = time.Now().Add(-smpTimeout - time.Second)
	if err := c.s.HCI.ProcessSecurity(); err != nil {
		t.Fatal(err)
	}
	pdus, _ := c.sent()
	c.expect(pdus)
	if ev := c.result(); ev.Reason != smpReasonUnspecified {
		t.Errorf("result = %+v", ev)
	}
}

func TestSMPTimeoutBlocksLink(t *testing.T) {
	c := newPairingStack(t, true, true)
	c.pair(smpAuthBonding|smpAuthSC, 0)
	c.s.HCI.smp.(*smp).last = time.Now().Add(-smpTimeout - time.Second)
	if err := c.s.HCI.ProcessSecurity(); err != nil {
		t.Fatal(err)
	}

	c.expect(c.send(smpPairingRequest, 3, 0, 1, 16, 0, 0))
	if err := c.s.HCI.RequestPairing(c.handle); err != errPairingTimedOut {
		t.Errorf("RequestPairing after a timeout = %v; want errPairingTimedOut", err)
	}

	// A new link with the same handle can pair.
	c.poll(event(EventDisconnComplete, 0x00, byte(c.handle), byte(c.handle>>8), ReasonRemoteUserTerminated))
	c.connect(c.handle, 0x01)
	c.pair(smpAuthBonding|smpAuthSC, 0)
}

func TestSMPEncryptionFails(t *testing.T) {
	c, _ := lescUntilDHKeyCheck(t, false)
	c.ltkRequest(c.handle, 0, [8]byte{})
	c.encrypt(0x06)
	if c.s.HCI.Encrypted(c.handle) {
		t.Error("link is encrypted")
	}
	if ev := c.result(); ev.Reason != smpReasonUnspecified {
		t.Errorf("result = %+v", ev)
	}
	if c.s.HCI.Bond() != nil {
		t.Error("stored a bond")
	}
}

func TestSMPSecurityRequest(t *testing.T) {
	c := newPairingStack(t, true, true)
	if err := c.s.HCI.RequestPairing(c.handle); err != nil {
		t.Fatal(err)
	}
	pdus, _ := c.sent()
	c.expect(pdus, smpSecurityRequest)
	if pdus[0][1] != smpAuthBonding|smpAuthSC {
		t.Errorf("AuthReq = %#x", pdus[0][1])
	}

	s := newTestStack(&fakeTransport{})
	if err := s.HCI.RequestPairing(testConnHandle); err != errPairingDisabled {
		t.Errorf("RequestPairing without pairing = %v", err)
	}
}

func TestLTKRequestWithoutPairing(t *testing.T) {
	_, f, err := pollOnce(t, leEvent(LEMetaLongTermKeyRequest, 0x40, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	c := &testCentral{t: t, f: f}
	_, cmds := c.sent()
	if len(cmds) != 1 {
		t.Fatalf("sent %d commands; want 1", len(cmds))
	}
	c.expectNegativeReply(cmds[0])
}

func TestSMPRandPool(t *testing.T) {
	op := uint16(OGFLECtrl<<OGFCommandPos | leCommandRandom)
	f := &fakeTransport{}
	for i := range 8 {
		f.replies = append(f.replies, commandComplete(op, 0, byte(i), 1, 2, 3, 4, 5, 6, 7))
	}
	s := newTestStack(f)
	p := &randPool{h: s.HCI}

	if err := p.fill(); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if p.n != len(p.buf) || len(f.tx) != 8 {
		t.Fatalf("pool has %d bytes after %d commands; want 64 after 8", p.n, len(f.tx))
	}

	var b [8]byte
	if _, err := io.ReadFull(p, b[:]); err != nil || b != [8]byte{7, 1, 2, 3, 4, 5, 6, 7} {
		t.Fatalf("Read = %v, %v", b, err)
	}
	var big [57]byte
	if _, err := p.Read(big[:]); err != errNoRandom {
		t.Errorf("Read past the pool = %v; want errNoRandom", err)
	}

	f.replies = append(f.replies, commandComplete(op, 0x01))
	if err := p.fill(); err != ErrCommandFailed {
		t.Errorf("fill with a failed command = %v; want ErrCommandFailed", err)
	}
}
