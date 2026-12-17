//go:build linux && !baremetal

package bluez

import (
	"testing"

	"github.com/godbus/dbus/v5"

	"tinygo.org/x/bluetooth/classic"
)

func TestDevice(t *testing.T) {
	props := map[string]dbus.Variant{
		"Address": dbus.MakeVariant("28:CD:C1:03:A2:4A"),
		"Class":   dbus.MakeVariant(uint32(classic.ClassLoudspeaker)),
		"Name":    dbus.MakeVariant("TinyGo speaker"),
		"RSSI":    dbus.MakeVariant(int16(-40)),
	}
	dv, ok := device(props)
	if !ok || dv.Addr.String() != "28:CD:C1:03:A2:4A" || dv.Name != "TinyGo speaker" || dv.RSSI != -40 || !dv.Audio() {
		t.Fatalf("device = %+v, %v", dv, ok)
	}

	delete(props, "Class")
	if _, ok := device(props); ok {
		t.Fatal("an LE only device was taken")
	}
}

func TestDevicePath(t *testing.T) {
	h := &Host{adapter: (&dbus.Conn{}).Object("org.bluez", "/org/bluez/hci0")}
	a, _ := classic.ParseAddr("28:CD:C1:03:A2:4A")
	if p := h.devicePath(a); p != "/org/bluez/hci0/dev_28_CD_C1_03_A2_4A" {
		t.Fatalf("path %s", p)
	}
}
