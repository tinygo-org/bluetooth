package hci

import (
	"io"

	"github.com/soypat/lcrypto/aes"
	"github.com/soypat/lcrypto/p256"
)

// smpCrypto holds the AES state for the SMP functions in Core v5.4 Vol 3 Part H
// section 2.2. All values are most significant octet first, as in Appendix D.
type smpCrypto struct {
	blk  aes.Block
	cmac aes.CMAC
}

// e is the security function e, AES-128 (section 2.2.1).
func (c *smpCrypto) e(key, plaintext *[16]byte) (out [16]byte) {
	_ = c.blk.Rekey(key[:])
	c.blk.Encrypt(&out, plaintext)
	return out
}

// aesCMAC is AES-CMAC from RFC 4493 (section 2.2.5).
func (c *smpCrypto) aesCMAC(key *[16]byte, m []byte) [16]byte {
	_ = c.cmac.Rekey(key[:])
	return c.cmac.MAC(m)
}

// zeroize wipes the key schedules.
func (c *smpCrypto) zeroize() {
	c.blk.Zeroize()
	c.cmac.Zeroize()
}

// c1 is the legacy confirm value function (section 2.2.3).
func (c *smpCrypto) c1(k, r *[16]byte, preq, pres *[7]byte, iat, rat byte, ia, ra *[6]byte) [16]byte {
	var p1, p2 [16]byte
	copy(p1[0:7], pres[:])
	copy(p1[7:14], preq[:])
	p1[14] = rat
	p1[15] = iat
	copy(p2[4:10], ia[:])
	copy(p2[10:16], ra[:])

	for i := range p1 {
		p1[i] ^= r[i]
	}
	x := c.e(k, &p1)
	for i := range x {
		x[i] ^= p2[i]
	}
	return c.e(k, &x)
}

// s1 is the legacy key generation function (section 2.2.4).
func (c *smpCrypto) s1(k, r1, r2 *[16]byte) [16]byte {
	var r [16]byte
	copy(r[0:8], r1[8:16])
	copy(r[8:16], r2[8:16])
	return c.e(k, &r)
}

// ah is the random address hash function (section 2.2.2).
func (c *smpCrypto) ah(irk *[16]byte, prand [3]byte) [3]byte {
	var r [16]byte
	copy(r[13:], prand[:])
	h := c.e(irk, &r)
	return [3]byte(h[13:])
}

// f4 is the LE Secure Connections confirm value function (section 2.2.6).
func (c *smpCrypto) f4(u, v *[32]byte, x *[16]byte, z byte) [16]byte {
	var m [65]byte
	copy(m[0:32], u[:])
	copy(m[32:64], v[:])
	m[64] = z
	return c.aesCMAC(x, m[:])
}

// smpF5Salt is SALT from section 2.2.7.
var smpF5Salt = [16]byte{0x6c, 0x88, 0x83, 0x91, 0xaa, 0xf5, 0xa5, 0x38, 0x60, 0x37, 0x0b, 0xdb, 0x5a, 0x60, 0x83, 0xbe}

// f5 is the LE Secure Connections key generation function (section 2.2.7).
func (c *smpCrypto) f5(w *[32]byte, n1, n2 *[16]byte, a1, a2 *[7]byte) (macKey, ltk [16]byte) {
	t := c.aesCMAC(&smpF5Salt, w[:])

	var m [53]byte
	copy(m[1:5], "btle")
	copy(m[5:21], n1[:])
	copy(m[21:37], n2[:])
	copy(m[37:44], a1[:])
	copy(m[44:51], a2[:])
	m[51] = 0x01 // Length is 256 bits.

	macKey = c.aesCMAC(&t, m[:])
	m[0] = 1
	ltk = c.aesCMAC(&t, m[:])
	return macKey, ltk
}

// f6 is the LE Secure Connections check value function (section 2.2.8).
func (c *smpCrypto) f6(w, n1, n2, r *[16]byte, ioCap *[3]byte, a1, a2 *[7]byte) [16]byte {
	var m [65]byte
	copy(m[0:16], n1[:])
	copy(m[16:32], n2[:])
	copy(m[32:48], r[:])
	copy(m[48:51], ioCap[:])
	copy(m[51:58], a1[:])
	copy(m[58:65], a2[:])
	return c.aesCMAC(w, m[:])
}

// smpKeys is the LE Secure Connections P-256 key pair (section 2.3.5.6.1).
// The public key is X then Y, each most significant octet first.
type smpKeys struct {
	ecdh   p256.Exchanger
	public [64]byte
}

// generate draws a new key pair from rand.
func (k *smpKeys) generate(rand io.Reader) error {
	var share [p256.ShareSize]byte
	if _, err := k.ecdh.ClientGenerateRekey(share[:], rand); err != nil {
		return err
	}
	copy(k.public[:], share[1:])
	return nil
}

// dhKey computes the DHKey with the peer public key. It returns an error if
// the peer key is not on the curve.
func (k *smpKeys) dhKey(peer *[64]byte) (dhKey [32]byte, err error) {
	var share [p256.ShareSize]byte
	share[0] = 4 // SEC1 uncompressed point.
	copy(share[1:], peer[:])
	_, err = k.ecdh.ClientShared(dhKey[:], share[:])
	return dhKey, err
}
