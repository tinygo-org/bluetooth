// SPDX-License-Identifier: BSD-3-Clause

package classic

import "testing"

func TestAddr(t *testing.T) {
	a, err := ParseAddr("28:CC:43:00:00:01")
	if err != nil {
		t.Fatal(err)
	}
	if a != (Addr{0x01, 0x00, 0x00, 0x43, 0xCC, 0x28}) {
		t.Fatalf("parsed %x", a[:])
	}
	if s := a.String(); s != "28:CC:43:00:00:01" {
		t.Fatalf("String = %s", s)
	}
	for _, bad := range []string{"", "28:CC:43:00:00", "28-CC-43-00-00-01", "28:CC:43:00:00:0G"} {
		if _, err := ParseAddr(bad); err == nil {
			t.Errorf("ParseAddr(%q) took it", bad)
		}
	}
}

func TestDeviceAudio(t *testing.T) {
	if !(Device{Class: ClassLoudspeaker}).Audio() {
		t.Error("a loudspeaker is not audio")
	}
	if (Device{Class: 0x5a020c}).Audio() {
		t.Error("a phone is audio")
	}
}

func TestMemKeys(t *testing.T) {
	m := MemKeys{}
	var s KeyStore = m
	a := Addr{1}
	if _, ok := s.Key(a); ok {
		t.Fatal("key before SetKey")
	}
	s.SetKey(a, [16]byte{9})
	if k, ok := s.Key(a); !ok || k[0] != 9 {
		t.Fatal("key not kept")
	}
	s.DeleteKey(a)
	if _, ok := s.Key(a); ok {
		t.Fatal("key after DeleteKey")
	}
}
