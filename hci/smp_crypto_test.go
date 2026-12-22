package hci

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// unhex decodes hex in the Core spec style, with spaces between words.
func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func checkHex(t *testing.T, name string, got []byte, want string) {
	t.Helper()
	if w := unhex(t, want); !bytes.Equal(got, w) {
		t.Errorf("%s = %x; want %x", name, got, w)
	}
}

// RFC 4493 section 4, as in Core v5.4 Vol 3 Part H Appendix D.1.
func TestSMPAESCMAC(t *testing.T) {
	var c smpCrypto
	key := [16]byte(unhex(t, "2b7e1516 28aed2a6 abf71588 09cf4f3c"))
	msg := unhex(t, "6bc1bee2 2e409f96 e93d7e11 7393172a ae2d8a57 1e03ac9c 9eb76fac 45af8e51 30c81c46 a35ce411 e5fbc119 1a0a52ef f69f2445 df4f9b17 ad2b417b e66c3710")
	for _, tc := range []struct {
		n    int
		want string
	}{
		{0, "bb1d6929 e9593728 7fa37d12 9b756746"},
		{16, "070a16b4 6b4d4144 f79bdd9d d04a287c"},
		{40, "dfa66747 de9ae630 30ca3261 1497c827"},
		{64, "51f0bebf 7e3b9d92 fc497417 79363cfe"},
	} {
		got := c.aesCMAC(&key, msg[:tc.n])
		checkHex(t, "AES-CMAC", got[:], tc.want)
	}
}

// Core v5.4 Vol 3 Part H Appendix D.2.
func TestSMPF4(t *testing.T) {
	var c smpCrypto
	u := [32]byte(unhex(t, "20b003d2 f297be2c 5e2c83a7 e9f9a5b9 eff49111 acf4fddb cc030148 0e359de6"))
	v := [32]byte(unhex(t, "55188b3d 32f6bb9a 900afcfb eed4e72a 59cb9ac2 f19d7cfb 6b4fdd49 f47fc5fd"))
	x := [16]byte(unhex(t, "d5cb8454 d177733e ffffb2ec 712baeab"))
	got := c.f4(&u, &v, &x, 0)
	checkHex(t, "f4", got[:], "f2c916f1 07a9bd1c f1eda1be a974872d")
}

// Core v5.4 Vol 3 Part H Appendix D.3.
func TestSMPF5(t *testing.T) {
	var c smpCrypto
	w := [32]byte(unhex(t, "ec0234a3 57c8ad05 341010a6 0a397d9b 99796b13 b4f866f1 868d34f3 73bfa698"))
	n1 := [16]byte(unhex(t, "d5cb8454 d177733e ffffb2ec 712baeab"))
	n2 := [16]byte(unhex(t, "a6e8e7cc 25a75f6e 216583f7 ff3dc4cf"))
	a1 := [7]byte(unhex(t, "00561237 37bfce"))
	a2 := [7]byte(unhex(t, "00a71370 2dcfc1"))
	macKey, ltk := c.f5(&w, &n1, &n2, &a1, &a2)
	checkHex(t, "MacKey", macKey[:], "2965f176 a1084a02 fd3f6a20 ce636e20")
	checkHex(t, "LTK", ltk[:], "69867911 69d7cd23 980522b5 94750a38")
}

// Core v5.4 Vol 3 Part H Appendix D.4.
func TestSMPF6(t *testing.T) {
	var c smpCrypto
	w := [16]byte(unhex(t, "2965f176 a1084a02 fd3f6a20 ce636e20"))
	n1 := [16]byte(unhex(t, "d5cb8454 d177733e ffffb2ec 712baeab"))
	n2 := [16]byte(unhex(t, "a6e8e7cc 25a75f6e 216583f7 ff3dc4cf"))
	r := [16]byte(unhex(t, "12a3343b b453bb54 08da42d2 0c2d0fc8"))
	ioCap := [3]byte(unhex(t, "010102"))
	a1 := [7]byte(unhex(t, "00561237 37bfce"))
	a2 := [7]byte(unhex(t, "00a71370 2dcfc1"))
	got := c.f6(&w, &n1, &n2, &r, &ioCap, &a1, &a2)
	checkHex(t, "f6", got[:], "e3c47398 9cd0e8c5 d26c0b09 da958f61")
}

// Core v5.4 Vol 3 Part H section 2.2.3.
func TestSMPC1(t *testing.T) {
	var c smpCrypto
	var k [16]byte
	r := [16]byte(unhex(t, "5783d521 56ad6f0e 6388274e c6702ee0"))
	preq := [7]byte(unhex(t, "07071000 000101"))
	pres := [7]byte(unhex(t, "05000800 000302"))
	ia := [6]byte(unhex(t, "a1a2a3a4 a5a6"))
	ra := [6]byte(unhex(t, "b1b2b3b4 b5b6"))
	got := c.c1(&k, &r, &preq, &pres, 1, 0, &ia, &ra)
	checkHex(t, "c1", got[:], "1e1e3fef 878988ea d2a74dc5 bef13b86")
}

// Core v5.4 Vol 3 Part H section 2.2.4.
func TestSMPS1(t *testing.T) {
	var c smpCrypto
	var k [16]byte
	r1 := [16]byte(unhex(t, "000f0e0d 0c0b0a09 11223344 55667788"))
	r2 := [16]byte(unhex(t, "01020304 05060708 99aabbcc ddeeff00"))
	got := c.s1(&k, &r1, &r2)
	checkHex(t, "s1", got[:], "9a1fe1f0 e8b0f49b 5b4216ae 796da062")
}

// The debug key pair from Core v5.4 Vol 3 Part H section 2.3.5.6.1.
func TestSMPKeys(t *testing.T) {
	priv := unhex(t, "3f49f6d4 a3c55f38 74c9b3e3 d2103f50 4aff607b eb40b799 5899b8a6 cd3c1abd")
	var a smpKeys
	if err := a.generate(bytes.NewReader(priv)); err != nil {
		t.Fatal(err)
	}
	checkHex(t, "public key", a.public[:],
		"20b003d2 f297be2c 5e2c83a7 e9f9a5b9 eff49111 acf4fddb cc030148 0e359de6"+
			"dc809c49 652aeb6d 63329abf 5a52155c 766345c2 8fed3024 741c8ed0 1589d28b")

	var b smpKeys
	if err := b.generate(bytes.NewReader(bytes.Repeat([]byte{0x5a}, 32))); err != nil {
		t.Fatal(err)
	}
	ab, err := a.dhKey(&b.public)
	if err != nil {
		t.Fatal(err)
	}
	ba, err := b.dhKey(&a.public)
	if err != nil {
		t.Fatal(err)
	}
	if ab != ba {
		t.Errorf("DHKey mismatch: %x and %x", ab, ba)
	}

	bad := b.public
	bad[63] ^= 1
	if _, err := a.dhKey(&bad); err == nil {
		t.Error("dhKey accepted a point that is not on the curve")
	}
}

func TestSMPCryptoAllocs(t *testing.T) {
	var c smpCrypto
	var k, r [16]byte
	var w [32]byte
	var a [7]byte
	allocs := testing.AllocsPerRun(10, func() {
		c.f5(&w, &k, &r, &a, &a)
		c.s1(&k, &r, &r)
		c.zeroize()
	})
	if allocs != 0 {
		t.Errorf("allocated %v times per run", allocs)
	}
}

// Core v5.4 Vol 3 Part H Appendix D.7.
func TestSMPAh(t *testing.T) {
	var c smpCrypto
	irk := [16]byte(unhex(t, "ec0234a3 57c8ad05 341010a6 0a397d9b"))
	got := c.ah(&irk, [3]byte{0x70, 0x81, 0x94})
	checkHex(t, "ah", got[:], "0dfbaa")
}
