package hci

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"io"
	"time"

	"tinygo.org/x/bluetooth/ble"
)

// Security Manager Protocol codes. See Core v5.4 Vol 3 Part H section 3.3.
const (
	smpPairingRequest        = 0x01
	smpPairingResponse       = 0x02
	smpPairingConfirm        = 0x03
	smpPairingRandom         = 0x04
	smpPairingFailed         = 0x05
	smpEncryptionInformation = 0x06
	smpCentralIdentification = 0x07
	smpIdentityInformation   = 0x08
	smpIdentityAddress       = 0x09
	smpSecurityRequest       = 0x0b
	smpPairingPublicKey      = 0x0c
	smpPairingDHKeyCheck     = 0x0d
)

// Pairing Failed reasons. See Core v5.4 Vol 3 Part H section 3.5.5.
const (
	smpReasonConfirmValueFailed  = 0x04
	smpReasonPairingNotSupported = 0x05
	smpReasonEncryptionKeySize   = 0x06
	smpReasonCommandNotSupported = 0x07
	smpReasonUnspecified         = 0x08
	smpReasonInvalidParameters   = 0x0a
	smpReasonDHKeyCheckFailed    = 0x0b
)

// Pairing Request and Response fields. See Core v5.4 Vol 3 Part H sections
// 3.5.1 and 3.6.1.
const (
	smpIONoInputNoOutput = 0x03
	smpIOMax             = 0x04

	smpAuthBondingMask = 0x03
	smpAuthBonding     = 0x01
	smpAuthSC          = 0x08

	smpKeyDistEnc = 0x01
	smpKeyDistID  = 0x02

	smpMinKeySize = 7
	smpMaxKeySize = 16
)

// roleLEPeripheral is the role of a link that a central made to this device.
// See Core v5.4 Vol 4 Part E section 7.7.65.1.
const roleLEPeripheral = 0x01

// smpTimeout ends a pairing that stalls. See Core v5.4 Vol 3 Part H section 3.4.
const smpTimeout = 30 * time.Second

// The steps of a pairing as responder.
const (
	smpIdle = iota
	smpWaitConfirm
	smpWaitPublicKey
	smpWaitRandom
	smpWaitDHKeyCheck
	smpWaitEncryption
	smpWaitIdentity
	smpWaitIdentityAddress
)

// The states of the LE Secure Connections DHKey.
const (
	dhKeyNone = iota
	dhKeyNeeded
	dhKeyReady
)

// The states of the link to the bonded peer.
const (
	bondLinkNone = iota
	bondLinkKeySent
	bondLinkEncrypted
)

var (
	errPairingDisabled = errors.New("bluetooth: pairing is not enabled")
	errNoRandom        = errors.New("bluetooth: no random bytes")
	errPairingTimedOut = errors.New("bluetooth: pairing timed out on this connection")
)

// Bond is the key of one bonded peer. The keys and Rand are in the order of the
// HCI commands and SMP PDUs, least significant octet first.
//
// Address is the identity address when the peer sent one. IRK then finds the
// peer behind a resolvable private address, and is zero if there is none.
type Bond struct {
	AddressType uint8
	Address     [6]byte
	LTK         [16]byte
	EDIV        uint16
	Rand        [8]byte
	IRK         [16]byte
}

// The kinds of SecurityEvent.
const (
	// SecurityPairingComplete marks the end of a pairing. Reason is zero on
	// success, else the SMP failure reason.
	SecurityPairingComplete = iota + 1

	// SecurityEncryptionChange marks an encryption change on an LE link.
	// Reason is the HCI status.
	SecurityEncryptionChange
)

// SecurityEvent is a pairing result or an encryption change.
type SecurityEvent struct {
	Handle uint16
	Kind   uint8
	Reason uint8
	flags  uint8
}

// The flags of SecurityEvent.
const (
	securityEncrypted = 1 << iota
	securityBonded
)

// IsEncrypted reports whether the link is encrypted after a
// SecurityEncryptionChange.
func (ev *SecurityEvent) IsEncrypted() bool {
	return ev.flags&securityEncrypted != 0
}

// IsBonded reports whether a SecurityPairingComplete made a bond.
func (ev *SecurityEvent) IsBonded() bool {
	return ev.flags&securityBonded != 0
}

const securityEventQueueLen = 4

// smpHandler is the pairing responder. It is an interface, so that a program
// that does not call EnablePairing does not link the SMP crypto.
type smpHandler interface {
	handlePDU(handle uint16, buf []byte) error
	ltkRequest(handle uint16, rand []byte, ediv uint16) error
	encrypted(handle uint16, status uint8, on bool) error
	disconnected(handle uint16)
	process() error
	securityRequest(handle uint16) error
	bond() *Bond
	isBonded(handle uint16) bool
	setBond(b *Bond)
}

// EnablePairing makes this device answer Just Works pairing as peripheral.
// With lesc it offers LE Secure Connections and makes a new P-256 key pair.
// With bonding it keeps the key of the last bonded peer in RAM.
func (h *HCI) EnablePairing(lesc, bonding bool) error {
	// The pairing functions take the own address, so it must be known.
	if h.address.MAC == (ble.MAC{}) {
		if err := h.ReadBdAddr(); err != nil {
			return err
		}
	}

	rnd := rand.Reader
	if rnd == nil {
		// TinyGo has no crypto/rand Reader on some chips, such as the
		// rp2040, so take random bytes from the controller.
		p := &randPool{h: h}
		if err := p.fill(); err != nil {
			return err
		}
		rnd = p
	}

	return h.enablePairing(lesc, bonding, rnd)
}

func (h *HCI) enablePairing(lesc, bonding bool, rnd io.Reader) error {
	s := &smp{h: h, rand: rnd, sc: lesc, bonding: bonding}
	if lesc {
		if err := s.keys.generate(rnd); err != nil {
			return err
		}
	}

	h.pollMu.Lock()
	if h.smp != nil {
		if b := h.smp.bond(); b != nil {
			s.bnd, s.hasBond = *b, true
		}
	}
	h.smp = s
	h.pollMu.Unlock()

	return nil
}

// ProcessSecurity does the slow pairing work, which is the LE Secure
// Connections DHKey, and ends a pairing that timed out. Call it often, but not
// from a packet handler.
func (h *HCI) ProcessSecurity() error {
	h.pollMu.Lock()
	s := h.smp
	h.pollMu.Unlock()

	if s == nil {
		return nil
	}

	return s.process()
}

// RequestPairing sends a Security Request, so that the central starts to
// pair or to encrypt. See Core v5.4 Vol 3 Part H section 3.6.7.
func (h *HCI) RequestPairing(handle uint16) error {
	h.pollMu.Lock()
	s := h.smp
	h.pollMu.Unlock()

	if s == nil {
		return errPairingDisabled
	}

	return s.securityRequest(handle)
}

// Bond returns a copy of the key of the bonded peer, or nil if there is none.
func (h *HCI) Bond() *Bond {
	h.pollMu.Lock()
	defer h.pollMu.Unlock()

	if h.smp == nil {
		return nil
	}

	b := h.smp.bond()
	if b == nil {
		return nil
	}
	c := *b

	return &c
}

// SetBond stores the key of a bonded peer, such as one read from flash.
func (h *HCI) SetBond(b Bond) error {
	h.pollMu.Lock()
	defer h.pollMu.Unlock()

	if h.smp == nil {
		return errPairingDisabled
	}

	h.smp.setBond(&b)

	return nil
}

// RemoveBond forgets the bonded peer.
func (h *HCI) RemoveBond() {
	h.pollMu.Lock()
	defer h.pollMu.Unlock()

	if h.smp != nil {
		h.smp.setBond(nil)
	}
}

// Encrypted reports whether an LE link is encrypted.
func (h *HCI) Encrypted(handle uint16) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	c := h.findConn(handle)

	return c != nil && c.encrypted
}

// Bonded reports whether the peer of an LE link has the address of the bonded
// one. Only encryption proves that it has the key.
func (h *HCI) Bonded(handle uint16) bool {
	h.pollMu.Lock()
	defer h.pollMu.Unlock()

	return h.bonded(handle)
}

// bonded is Bonded for the poller.
func (h *HCI) bonded(handle uint16) bool {
	return h.smp != nil && h.smp.isBonded(handle)
}

// NextSecurityEvent takes the oldest queued security event. It returns nil
// when the queue is empty.
func (h *HCI) NextSecurityEvent() *SecurityEvent {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.secEventLen == 0 {
		return nil
	}

	ev := h.secEvents[h.secEventHead]
	h.secEventHead = (h.secEventHead + 1) % securityEventQueueLen
	h.secEventLen--

	return &ev
}

func (h *HCI) queueSecurityEvent(ev SecurityEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.secEventLen == securityEventQueueLen {
		if debug {
			println("hci security event queue full, dropping", ev.Handle)
		}
		return
	}

	h.secEvents[(h.secEventHead+h.secEventLen)%securityEventQueueLen] = ev
	h.secEventLen++
}

// handleSMP gives an SMP PDU to the responder. Without one it rejects
// pairing. See Core v5.4 Vol 3 Part H section 3.5.5.
func (h *HCI) handleSMP(handle uint16, buf []byte) error {
	if len(buf) == 0 {
		return nil
	}

	if h.smp != nil {
		return h.smp.handlePDU(handle, buf)
	}

	switch buf[0] {
	case smpPairingRequest, smpSecurityRequest:
		return h.SendACLPacket(handle, CIDSecurity, []byte{smpPairingFailed, smpReasonPairingNotSupported})
	}

	return nil
}

// handleLTKRequest answers an LE Long Term Key Request. See Core v5.4 Vol 4
// Part E section 7.7.65.5.
func (h *HCI) handleLTKRequest(buf []byte) error {
	if len(buf) < 15 {
		return ErrInvalidPacket
	}

	handle := binary.LittleEndian.Uint16(buf[3:]) & 0x0fff
	if h.smp != nil {
		return h.smp.ltkRequest(handle, buf[5:13], binary.LittleEndian.Uint16(buf[13:]))
	}

	return h.ltkNegativeReply(handle)
}

// handleEncryptionChange keeps the encryption state of an LE link. It takes
// the fields of an Encryption Change or Encryption Key Refresh Complete event.
// See Core v5.4 Vol 4 Part E sections 7.7.8 and 7.7.39.
func (h *HCI) handleEncryptionChange(status uint8, handle uint16, on bool) error {
	on = status == 0 && on

	h.mu.Lock()
	if c := h.findConn(handle); c != nil {
		c.encrypted = on
	}
	h.mu.Unlock()

	ev := SecurityEvent{Handle: handle, Kind: SecurityEncryptionChange, Reason: status}
	if on {
		ev.flags |= securityEncrypted
	}
	h.queueSecurityEvent(ev)

	if h.smp != nil {
		return h.smp.encrypted(handle, status, on)
	}

	return nil
}

func (h *HCI) ltkReply(handle uint16, ltk *[16]byte) error {
	var b [18]byte
	binary.LittleEndian.PutUint16(b[0:], handle)
	copy(b[2:], ltk[:])

	return h.SendWithoutResponse(OGFLECtrl<<OGFCommandPos|leCommandLongTermKeyReply, b[:])
}

func (h *HCI) ltkNegativeReply(handle uint16) error {
	var b [2]byte
	binary.LittleEndian.PutUint16(b[0:], handle)

	return h.SendWithoutResponse(OGFLECtrl<<OGFCommandPos|leCommandLongTermKeyNegativeReply, b[:])
}

// smp is the state of a Just Works responder. Only one pairing runs at a
// time. The poller holds pollMu while it uses the state, and process takes
// pollMu too. The values for smpCrypto are in spec order, most significant
// octet first.
type smp struct {
	h       *HCI
	rand    io.Reader
	sc      bool
	bonding bool
	crypto  smpCrypto
	keys    smpKeys

	bnd     Bond
	hasBond bool

	// The link that encrypts with the key of the bond.
	bndHandle uint16
	bndLink   uint8

	// The pairing that runs.
	handle  uint16
	phase   uint8
	useSC   bool
	bondNow bool
	keyDist uint8
	wantID  bool
	keySize uint8
	gen     uint32
	last    time.Time

	preq, pres [7]byte
	ia, ra     [6]byte
	iat, rat   uint8

	peerKey [64]byte
	confirm [16]byte
	na, nb  [16]byte
	ea      [16]byte
	eaReady bool
	dhState uint8
	dhKey   [32]byte

	// ltk is the STK or LTK to encrypt with, in HCI order.
	ltk [16]byte

	// newBond is the bond of the pairing that runs, until all keys are here.
	newBond Bond
}

func (s *smp) bond() *Bond {
	if !s.hasBond {
		return nil
	}

	return &s.bnd
}

// isBonded reports whether the peer of a link is the bonded one, by its
// address or by its resolvable private address.
func (s *smp) isBonded(handle uint16) bool {
	if !s.hasBond {
		return false
	}

	s.h.mu.Lock()
	c := s.h.findConn(handle)
	var peer [6]byte
	var random bool
	if c != nil {
		peer, random = c.peer, c.peerType&1 == 1
	}
	s.h.mu.Unlock()

	switch {
	case c == nil:
		return false
	case peer == s.bnd.Address && random == (s.bnd.AddressType&1 == 1):
		return true
	}

	return random && s.resolve(&peer)
}

// resolve reports whether the IRK of the bond made a resolvable private
// address. See Core v5.4 Vol 6 Part B section 1.3.2.2.
func (s *smp) resolve(addr *[6]byte) bool {
	if addr[5]>>6 != 0x01 || s.bnd.IRK == [16]byte{} {
		return false
	}

	var a [6]byte
	swap(a[:], addr[:])
	var irk [16]byte
	swap(irk[:], s.bnd.IRK[:])
	hash := s.crypto.ah(&irk, [3]byte(a[0:3]))
	clear(irk[:])

	return hash == [3]byte(a[3:6])
}

// setBond stores a copy of b, or forgets the bond if b is nil.
func (s *smp) setBond(b *Bond) {
	if b == nil {
		s.bnd, s.hasBond = Bond{}, false
	} else {
		s.bnd, s.hasBond = *b, true
	}
	s.bndLink = bondLinkNone
	s.h.att.clearBondCCCDs()
}

func (s *smp) send(pdu []byte) error {
	return s.h.SendACLPacket(s.handle, CIDSecurity, pdu)
}

// fail sends Pairing Failed and ends the pairing.
func (s *smp) fail(reason uint8) error {
	err := s.send([]byte{smpPairingFailed, reason})
	s.finish(reason)
	return err
}

// finish ends the pairing and reports the result.
func (s *smp) finish(reason uint8) {
	if s.phase == smpIdle {
		return
	}

	ev := SecurityEvent{Handle: s.handle, Kind: SecurityPairingComplete, Reason: reason}
	if reason == 0 && s.bondNow {
		ev.flags |= securityBonded
	}
	s.h.queueSecurityEvent(ev)

	s.phase = smpIdle
	s.dhState = dhKeyNone
	s.eaReady = false
	s.gen++
	clear(s.dhKey[:])
	clear(s.ltk[:])
	s.newBond = Bond{}
	clear(s.na[:])
	clear(s.nb[:])
	s.crypto.zeroize()
}

// timedOut reports whether a pairing timed out on a link. Such a link takes no
// more SMP PDUs. See Core v5.4 Vol 3 Part H section 3.4.
func (s *smp) timedOut(handle uint16) bool {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()

	c := s.h.findConn(handle)

	return c != nil && c.smpTimedOut
}

func (s *smp) handlePDU(handle uint16, buf []byte) error {
	if s.timedOut(handle) {
		return nil
	}

	code := buf[0]

	if s.phase == smpIdle || handle != s.handle {
		reason := uint8(0)
		switch code {
		case smpPairingRequest:
			if s.phase == smpIdle {
				return s.pairingRequest(handle, buf)
			}
			// Another link pairs now. This one can try again later.
			reason = smpReasonUnspecified
		case smpSecurityRequest:
			reason = smpReasonPairingNotSupported
		}
		if reason == 0 {
			return nil
		}
		return s.h.SendACLPacket(handle, CIDSecurity, []byte{smpPairingFailed, reason})
	}

	s.last = time.Now()

	switch {
	case code == smpPairingFailed:
		reason := uint8(smpReasonUnspecified)
		if len(buf) > 1 {
			reason = buf[1]
		}
		s.finish(reason)
		return nil
	case code == smpPairingConfirm && s.phase == smpWaitConfirm && len(buf) == 17:
		return s.pairingConfirm(buf[1:])
	case code == smpPairingPublicKey && s.phase == smpWaitPublicKey && len(buf) == 65:
		return s.publicKey(buf[1:])
	case code == smpPairingRandom && s.phase == smpWaitRandom && len(buf) == 17:
		return s.pairingRandom(buf[1:])
	case code == smpPairingDHKeyCheck && s.phase == smpWaitDHKeyCheck && len(buf) == 17:
		swap(s.ea[:], buf[1:])
		s.eaReady = true
		if s.dhState == dhKeyReady {
			return s.checkDHKey()
		}
		return nil
	case code == smpIdentityInformation && s.phase == smpWaitIdentity && len(buf) == 17:
		copy(s.newBond.IRK[:], buf[1:])
		s.phase = smpWaitIdentityAddress
		return nil
	case code == smpIdentityAddress && s.phase == smpWaitIdentityAddress && len(buf) == 8 && buf[1] <= 1:
		s.newBond.AddressType = buf[1]
		copy(s.newBond.Address[:], buf[2:])
		s.finishBond()
		return nil
	case code > smpPairingDHKeyCheck:
		return s.fail(smpReasonCommandNotSupported)
	}

	// A PDU out of order or with a wrong length ends the pairing.
	return s.fail(smpReasonUnspecified)
}

// pairingRequest answers a Pairing Request with a Pairing Response. See Core
// v5.4 Vol 3 Part H section 3.5.1.
func (s *smp) pairingRequest(handle uint16, req []byte) error {
	var (
		peer     [6]byte
		peerType uint8
		role     uint8
	)
	s.h.mu.Lock()
	c := s.h.findConn(handle)
	if c != nil {
		peer, peerType, role = c.peer, c.peerType, c.role
	}
	s.h.mu.Unlock()

	reason := uint8(0)
	switch {
	case c == nil || role != roleLEPeripheral:
		reason = smpReasonCommandNotSupported
	case len(req) != 7 || req[1] > smpIOMax:
		reason = smpReasonInvalidParameters
	case req[4] < smpMinKeySize || req[4] > smpMaxKeySize:
		reason = smpReasonEncryptionKeySize
	}
	if reason != 0 {
		return s.h.SendACLPacket(handle, CIDSecurity, []byte{smpPairingFailed, reason})
	}

	authReq := req[3]
	s.useSC = s.sc && authReq&smpAuthSC != 0
	s.bondNow = s.bonding && authReq&smpAuthBondingMask == smpAuthBonding
	s.keySize = req[4]

	res := [7]byte{smpPairingResponse, smpIONoInputNoOutput, 0, 0, smpMaxKeySize, 0, 0}
	if s.bonding {
		res[3] |= smpAuthBonding
	}
	if s.sc {
		res[3] |= smpAuthSC
	}

	// The LE Secure Connections LTK comes from f5, so only legacy pairing
	// sends one. This side asks for the identity, to know the peer again when
	// its private address changes.
	s.keyDist = 0
	if s.bondNow && !s.useSC {
		s.keyDist = req[6] & smpKeyDistEnc
	}
	res[6] = s.keyDist
	s.wantID = s.bondNow && req[5]&smpKeyDistID != 0
	if s.wantID {
		res[5] = smpKeyDistID
	}

	s.handle = handle
	s.gen++
	s.last = time.Now()
	swap(s.preq[:], req)
	swap(s.pres[:], res[:])
	swap(s.ia[:], peer[:])
	s.iat = peerType & 1
	own := s.h.address
	swap(s.ra[:], own.MAC[:])
	s.rat = 0
	if own.IsRandom() {
		s.rat = 1
	}

	if s.useSC {
		s.phase = smpWaitPublicKey
	} else {
		s.phase = smpWaitConfirm
	}

	return s.send(res[:])
}

// pairingConfirm takes the legacy Mconfirm and sends Sconfirm. The TK of Just
// Works is zero. See Core v5.4 Vol 3 Part H section 2.3.5.5.
func (s *smp) pairingConfirm(v []byte) error {
	swap(s.confirm[:], v)
	if _, err := io.ReadFull(s.rand, s.nb[:]); err != nil {
		return s.fail(smpReasonUnspecified)
	}

	var tk [16]byte
	c := s.crypto.c1(&tk, &s.nb, &s.preq, &s.pres, s.iat, s.rat, &s.ia, &s.ra)
	s.phase = smpWaitRandom

	return s.sendValue(smpPairingConfirm, &c)
}

// publicKey takes the initiator public key, and sends ours and the confirm
// value Cb. See Core v5.4 Vol 3 Part H section 2.3.5.6.2.
func (s *smp) publicKey(v []byte) error {
	swap(s.peerKey[0:32], v[0:32])
	swap(s.peerKey[32:64], v[32:64])

	// A peer that sends back our own key is an attack. See Core v5.4 Vol 3
	// Part H section 2.3.5.6.1.
	if subtle.ConstantTimeCompare(s.peerKey[:32], s.keys.public[:32]) == 1 {
		return s.fail(smpReasonInvalidParameters)
	}

	if _, err := io.ReadFull(s.rand, s.nb[:]); err != nil {
		return s.fail(smpReasonUnspecified)
	}

	var pk [65]byte
	pk[0] = smpPairingPublicKey
	swap(pk[1:33], s.keys.public[0:32])
	swap(pk[33:65], s.keys.public[32:64])
	if err := s.send(pk[:]); err != nil {
		return err
	}

	c := s.crypto.f4((*[32]byte)(s.keys.public[:32]), (*[32]byte)(s.peerKey[:32]), &s.nb, 0)
	s.phase = smpWaitRandom
	s.dhState = dhKeyNeeded

	return s.sendValue(smpPairingConfirm, &c)
}

// pairingRandom takes the initiator random value and sends ours. For legacy
// pairing it also checks Mconfirm and makes the STK.
func (s *smp) pairingRandom(v []byte) error {
	swap(s.na[:], v)

	if s.useSC {
		s.phase = smpWaitDHKeyCheck
		return s.sendValue(smpPairingRandom, &s.nb)
	}

	var tk [16]byte
	c := s.crypto.c1(&tk, &s.na, &s.preq, &s.pres, s.iat, s.rat, &s.ia, &s.ra)
	if subtle.ConstantTimeCompare(c[:], s.confirm[:]) != 1 {
		return s.fail(smpReasonConfirmValueFailed)
	}

	stk := s.crypto.s1(&tk, &s.nb, &s.na)
	s.setLTK(&stk)
	clear(stk[:])
	s.phase = smpWaitEncryption

	return s.sendValue(smpPairingRandom, &s.nb)
}

// process computes the DHKey and ends a pairing that timed out.
func (s *smp) process() error {
	h := s.h

	if p, ok := s.rand.(*randPool); ok {
		if err := p.fill(); err != nil {
			return err
		}
	}

	h.pollMu.Lock()
	if s.phase != smpIdle && time.Since(s.last) > smpTimeout {
		// No SMP PDU may follow a timeout. See Core v5.4 Vol 3 Part H
		// section 3.4.
		h.mu.Lock()
		if c := h.findConn(s.handle); c != nil {
			c.smpTimedOut = true
		}
		h.mu.Unlock()
		s.finish(smpReasonUnspecified)
	}
	h.pollMu.Unlock()

	return s.computeDHKey()
}

// computeDHKey is not inlined, so that process uses less stack when it waits
// for random bytes.
//
//go:noinline
func (s *smp) computeDHKey() error {
	h := s.h

	h.pollMu.Lock()
	need := s.dhState == dhKeyNeeded
	gen := s.gen
	peer := s.peerKey
	h.pollMu.Unlock()

	if !need {
		return nil
	}

	// The scalar multiplication is slow, so it runs without a lock. Only one
	// pairing runs at a time, so nothing else uses the key pair.
	dh, err := s.keys.dhKey(&peer)

	h.pollMu.Lock()
	defer h.pollMu.Unlock()

	if s.gen != gen || s.dhState != dhKeyNeeded {
		clear(dh[:])
		return nil
	}
	if err != nil {
		// The peer key is not on the curve. See Core v5.4 Vol 3 Part H
		// section 2.3.5.6.1.
		return s.fail(smpReasonDHKeyCheckFailed)
	}

	s.dhKey = dh
	clear(dh[:])
	s.dhState = dhKeyReady
	if s.eaReady {
		return s.checkDHKey()
	}

	return nil
}

// checkDHKey checks Ea from the initiator and sends Eb. See Core v5.4 Vol 3
// Part H section 2.3.5.6.5.
func (s *smp) checkDHKey() error {
	var a, b [7]byte
	a[0] = s.iat
	copy(a[1:], s.ia[:])
	b[0] = s.rat
	copy(b[1:], s.ra[:])

	macKey, ltk := s.crypto.f5(&s.dhKey, &s.na, &s.nb, &a, &b)

	// IOcap is AuthReq, OOB data flag and IO capability, which are octets 3
	// to 5 of the PDU in spec order.
	var r [16]byte
	ioA := [3]byte(s.preq[3:6])
	ea := s.crypto.f6(&macKey, &s.na, &s.nb, &r, &ioA, &a, &b)
	if subtle.ConstantTimeCompare(ea[:], s.ea[:]) != 1 {
		clear(macKey[:])
		clear(ltk[:])
		return s.fail(smpReasonDHKeyCheckFailed)
	}

	ioB := [3]byte(s.pres[3:6])
	eb := s.crypto.f6(&macKey, &s.nb, &s.na, &r, &ioB, &b, &a)
	clear(macKey[:])
	s.setLTK(&ltk)
	clear(ltk[:])
	s.phase = smpWaitEncryption

	return s.sendValue(smpPairingDHKeyCheck, &eb)
}

// setLTK keeps a key in spec order as the key to encrypt with, cut to the
// agreed key size. See Core v5.4 Vol 3 Part H section 2.3.4.
func (s *smp) setLTK(k *[16]byte) {
	swap(s.ltk[:], k[:])
	clear(s.ltk[s.keySize:])
}

// sendValue sends a PDU with a 128 bit value in spec order.
func (s *smp) sendValue(code uint8, v *[16]byte) error {
	var pdu [17]byte
	pdu[0] = code
	swap(pdu[1:], v[:])
	return s.send(pdu[:])
}

// ltkRequest gives the controller the key of the pairing that runs, or of the
// bonded peer.
func (s *smp) ltkRequest(handle uint16, rnd []byte, ediv uint16) error {
	r := [8]byte(rnd)

	if s.phase == smpWaitEncryption && handle == s.handle && ediv == 0 && r == [8]byte{} {
		return s.h.ltkReply(handle, &s.ltk)
	}

	if s.hasBond && ediv == s.bnd.EDIV && r == s.bnd.Rand && s.isBonded(handle) {
		if s.bndLink != bondLinkEncrypted || s.bndHandle != handle {
			s.bndHandle, s.bndLink = handle, bondLinkKeySent
		}
		return s.h.ltkReply(handle, &s.bnd.LTK)
	}

	return s.h.ltkNegativeReply(handle)
}

// encrypted completes a pairing once the link encrypts with its key. For
// legacy pairing with bonding it first sends the LTK. See Core v5.4 Vol 3
// Part H section 3.6.1.
func (s *smp) encrypted(handle uint16, status uint8, on bool) error {
	if s.phase != smpWaitEncryption || handle != s.handle {
		s.bondEncrypted(handle, on)
		return nil
	}

	if !on {
		s.finish(smpReasonUnspecified)
		return nil
	}

	// A legacy pairing makes a bond only when the initiator asks for the LTK.
	s.bondNow = s.bondNow && (s.useSC || s.keyDist&smpKeyDistEnc != 0)
	if s.bondNow {
		s.newBond = Bond{AddressType: s.iat}
		swap(s.newBond.Address[:], s.ia[:])

		if s.useSC {
			s.newBond.LTK = s.ltk
		} else if err := s.distributeLTK(&s.newBond); err != nil {
			s.finish(smpReasonUnspecified)
			return err
		}
	}

	// The peer sends its identity after the keys of this side. See Core v5.4
	// Vol 3 Part H section 3.6.1.
	if s.wantID {
		s.phase = smpWaitIdentity
		s.last = time.Now()
		return nil
	}

	s.finishBond()

	return nil
}

// finishBond ends a pairing that has all its keys.
func (s *smp) finishBond() {
	if s.bondNow {
		s.setBond(&s.newBond)
		s.bndHandle, s.bndLink = s.handle, bondLinkEncrypted
	}
	s.finish(0)
}

// bondEncrypted gives the bonded peer its CCCD values back. It waits for
// encryption, since only that proves the peer has the key.
func (s *smp) bondEncrypted(handle uint16, on bool) {
	switch {
	case s.bndLink == bondLinkNone || handle != s.bndHandle:
	case !on:
		s.bndLink = bondLinkNone
	case s.bndLink == bondLinkKeySent:
		s.bndLink = bondLinkEncrypted
		s.h.att.restoreCCCDs(handle)
	}
}

// distributeLTK makes a new LTK, EDIV and Rand and sends them to the
// initiator. See Core v5.4 Vol 3 Part H sections 3.6.2 and 3.6.3.
func (s *smp) distributeLTK(b *Bond) error {
	var r [26]byte
	if _, err := io.ReadFull(s.rand, r[:]); err != nil {
		return err
	}
	copy(b.LTK[:], r[0:16])
	clear(b.LTK[s.keySize:])
	b.EDIV = binary.LittleEndian.Uint16(r[16:])
	copy(b.Rand[:], r[18:26])
	clear(r[:])

	var info [17]byte
	info[0] = smpEncryptionInformation
	copy(info[1:], b.LTK[:])
	err := s.send(info[:])
	clear(info[:])
	if err != nil {
		return err
	}

	var id [11]byte
	id[0] = smpCentralIdentification
	binary.LittleEndian.PutUint16(id[1:], b.EDIV)
	copy(id[3:], b.Rand[:])

	return s.send(id[:])
}

// disconnected runs before ATT forgets the connection.
func (s *smp) disconnected(handle uint16) {
	if handle == s.bndHandle {
		if s.bndLink == bondLinkEncrypted {
			s.h.att.saveCCCDs(handle)
		}
		s.bndLink = bondLinkNone
	}
	if handle == s.handle {
		s.finish(smpReasonUnspecified)
	}
}

func (s *smp) securityRequest(handle uint16) error {
	if s.timedOut(handle) {
		return errPairingTimedOut
	}

	auth := uint8(0)
	if s.bonding {
		auth |= smpAuthBonding
	}
	if s.sc {
		auth |= smpAuthSC
	}

	return s.h.SendACLPacket(handle, CIDSecurity, []byte{smpSecurityRequest, auth})
}

// swap copies src into dst in reverse octet order. It converts between the
// wire order of SMP and HCI and the spec order of the SMP functions.
func swap(dst, src []byte) {
	n := len(src)
	for i := range n {
		dst[i] = src[n-1-i]
	}
}

// randPool keeps random bytes from HCI LE Rand. A packet handler cannot wait
// for a command, so fill tops up the pool outside Poll. See Core v5.4 Vol 4
// Part E section 7.8.23.
type randPool struct {
	h   *HCI
	buf [64]byte
	n   int
}

// fill tops up the pool. It must not run in a packet handler.
func (p *randPool) fill() error {
	for {
		p.h.pollMu.Lock()
		full := p.n > len(p.buf)-8
		p.h.pollMu.Unlock()
		if full {
			return nil
		}

		var r [8]byte
		status, n, err := p.h.sendCommand(OGFLECtrl<<OGFCommandPos|leCommandRandom, nil, r[:])
		if err != nil {
			return err
		}
		if status != 0 || n != len(r) {
			return ErrCommandFailed
		}

		p.h.pollMu.Lock()
		p.n += copy(p.buf[p.n:], r[:])
		p.h.pollMu.Unlock()
		clear(r[:])
	}
}

// Read takes bytes from the pool. The caller holds pollMu, or is the only
// user of the pool.
func (p *randPool) Read(b []byte) (int, error) {
	if len(b) > p.n {
		return 0, errNoRandom
	}

	p.n -= len(b)
	copy(b, p.buf[p.n:p.n+len(b)])
	clear(p.buf[p.n : p.n+len(b)])

	return len(b), nil
}
