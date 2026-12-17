// SPDX-License-Identifier: BSD-3-Clause

package hcihost

import (
	"errors"
	"time"

	"tinygo.org/x/bluetooth/hci"
)

// pairingEvent answers the link key and pairing questions of the controller.
// Every one of these events starts with the address of the device. See Core
// v5.4 Vol 4 Part E sections 7.7.22 to 7.7.24 and 7.7.40 to 7.7.42.
func (h *Host) pairingEvent(code byte, p []byte) {
	a := addrOf(p)
	switch code {
	case hci.EventLinkKeyRequest:
		h.mu.Lock()
		anew := h.anewSet && h.anew == a
		h.mu.Unlock()
		if h.PairAnew != nil && h.PairAnew(a) {
			anew = true
		}
		if k, ok := h.key(a); ok && !anew {
			r := make([]byte, 22)
			copy(r, a[:])
			copy(r[6:], k[:])
			h.reply(opLinkKeyReply, r)
		} else {
			h.reply(opLinkKeyNegativeReply, a[:])
		}
	case hci.EventLinkKeyNotification:
		if len(p) >= 22 {
			var k [16]byte
			copy(k[:], p[6:22])
			h.setKey(a, k)
		}
	case hci.EventPINCodeRequest:
		// Legacy pairing tries each of PINs in turn.
		if !h.pairable(a) {
			h.reply(opPINCodeNegativeReply, a[:])
			return
		}
		pin := h.nextPIN(a)
		r := make([]byte, 23)
		copy(r, a[:])
		r[6] = byte(len(pin))
		copy(r[7:], pin)
		h.reply(opPINCodeReply, r)
	case hci.EventIOCapabilityRequest:
		if !h.pairable(a) {
			r := make([]byte, 7)
			copy(r, a[:])
			r[6] = 0x18 // pairing not allowed
			h.reply(opIOCapabilityNegReply, r)
			return
		}
		r := make([]byte, 9)
		copy(r, a[:])
		r[6] = 0x03 // no input, no output, so Just Works
		r[7] = 0x00 // no out of band data
		r[8] = 0x04 // general bonding, no MITM protection
		h.reply(opIOCapabilityReply, r)
	case hci.EventUserConfirmationRequest:
		if !h.pairable(a) {
			h.reply(opUserConfirmationNeg, a[:])
			return
		}
		h.reply(opUserConfirmationReply, a[:])
	}
}

// Secure authenticates the link, and pairs if needed, then encrypts it. It
// retries LMP collisions. A failed new pairing keeps the old key.
func (c *Conn) Secure() error {
	err := c.secure()
	for i := 0; i < 3 && collided(err); i++ {
		time.Sleep(time.Duration(200+time.Now().UnixNano()%300) * time.Millisecond)
		err = c.secure()
	}
	if err == Status(0x05) || err == Status(0x06) {
		c.h.mu.Lock()
		c.h.anew, c.h.anewSet = c.Addr, true
		c.h.mu.Unlock()
		err = c.secure()
		c.h.mu.Lock()
		c.h.anewSet = false
		c.h.mu.Unlock()
	}
	return err
}

// collided reports an LMP transaction collision, which is worth a retry. See
// Core v5.4 Vol 1 Part F sections 2.35 and 2.42.
func collided(err error) bool {
	return err == Status(0x23) || err == Status(0x2A)
}

func (c *Conn) secure() error {
	h := c.h
	hp := handleParams(c.Handle)
	w := h.watch(1, func(code byte, p []byte) bool {
		return code == hci.EventAuthComplete && len(p) >= 3 && le16(p[1:])&0x0FFF == c.Handle
	})
	if _, err := h.Command(opAuthenticationRequest, hp); err != nil {
		h.unwatch(w)
		return err
	}
	e, err := c.wait(w, 30*time.Second)
	h.unwatch(w)
	if err != nil {
		return err
	}
	if e[1] != 0 {
		return Status(e[1])
	}
	w = h.watch(1, func(code byte, p []byte) bool {
		return code == hci.EventEncryptionChange && len(p) >= 4 && le16(p[1:])&0x0FFF == c.Handle
	})
	defer h.unwatch(w)
	if _, err := h.Command(opSetConnectionEncrypt, append(hp, 1)); err != nil {
		return err
	}
	e, err = c.wait(w, 10*time.Second)
	if err != nil {
		return err
	}
	if e[1] != 0 {
		return Status(e[1])
	}
	if e[4] == 0 {
		return errors.New("hcihost: the link stayed unencrypted")
	}
	return nil
}
