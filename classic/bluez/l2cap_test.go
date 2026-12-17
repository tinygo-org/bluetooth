//go:build linux && !baremetal

package bluez

import (
	"testing"
	"unsafe"

	"tinygo.org/x/bluetooth/classic"
)

func TestSockaddr(t *testing.T) {
	a, _ := classic.ParseAddr("28:CD:C1:03:A2:4A")
	sa := sockaddr(a, 0x1001)
	if sa.Addr != [6]byte{0x28, 0xCD, 0xC1, 0x03, 0xA2, 0x4A} || sa.PSM != 0x1001 {
		t.Fatalf("sockaddr %x psm %x", sa.Addr, sa.PSM)
	}
}

// struct l2cap_options in include/net/bluetooth/l2cap.h is 12 bytes.
func TestL2capOptsSize(t *testing.T) {
	var o l2capOpts
	if n := unsafe.Sizeof(o); n != 12 {
		t.Fatalf("size %d", n)
	}
	if off := unsafe.Offsetof(o.txwinSize); off != 10 {
		t.Fatalf("txwin_size at %d", off)
	}
}
