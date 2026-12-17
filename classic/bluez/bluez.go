//go:build linux && !baremetal

// Package bluez drives Bluetooth Classic (BR/EDR) on Linux through BlueZ. It
// finds and pairs devices over D-Bus. BlueZ keeps the link keys. See
// https://git.kernel.org/pub/scm/bluetooth/bluez.git/tree/doc
package bluez

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"tinygo.org/x/bluetooth/classic"
)

// Host is the BR/EDR side of a BlueZ adapter.
type Host struct {
	// Name, if set, is given to the adapter as its alias by Init.
	Name string
	// MTU is the largest packet Dial and Listen channels take. 0 keeps the
	// kernel default of 672.
	MTU int
	// Secure makes Dial and Listen ask for an encrypted link.
	Secure bool

	bus     *dbus.Conn
	adapter dbus.BusObject
	addr    classic.Addr

	mu    sync.Mutex
	allow func(classic.Addr) bool
	agent bool
}

// New makes a host on the adapter at path, such as /org/bluez/hci0.
func New(bus *dbus.Conn, path dbus.ObjectPath) *Host {
	return &Host{bus: bus, adapter: bus.Object("org.bluez", path)}
}

var errNotPowered = errors.New("bluez: adapter is not powered")

// Init reads the adapter address and sets its alias to Name.
func (h *Host) Init() error {
	powered, err := h.adapter.GetProperty("org.bluez.Adapter1.Powered")
	if err != nil {
		return err
	}
	if on, _ := powered.Value().(bool); !on {
		return errNotPowered
	}
	v, err := h.adapter.GetProperty("org.bluez.Adapter1.Address")
	if err != nil {
		return err
	}
	s, _ := v.Value().(string)
	if h.addr, err = classic.ParseAddr(s); err != nil {
		return err
	}
	if h.Name != "" {
		return h.adapter.SetProperty("org.bluez.Adapter1.Alias", dbus.MakeVariant(h.Name))
	}
	return nil
}

// Addr is the adapter address, after Init.
func (h *Host) Addr() classic.Addr { return h.addr }

// SetDiscoverable sets whether others can find the adapter by inquiry. BlueZ
// turns it off again after its DiscoverableTimeout.
func (h *Host) SetDiscoverable(on bool) error {
	return h.adapter.SetProperty("org.bluez.Adapter1.Discoverable", dbus.MakeVariant(on))
}

// Inquiry finds BR/EDR devices for d.
func (h *Host) Inquiry(d time.Duration) ([]classic.Device, error) {
	signal := make(chan *dbus.Signal, 32)
	h.bus.Signal(signal)
	defer h.bus.RemoveSignal(signal)
	match := []dbus.MatchOption{dbus.WithMatchSender("org.bluez")}
	if err := h.bus.AddMatchSignal(match...); err != nil {
		return nil, err
	}
	defer h.bus.RemoveMatchSignal(match...)

	err := h.adapter.Call("org.bluez.Adapter1.SetDiscoveryFilter", 0, map[string]interface{}{
		"Transport": "bredr",
	}).Err
	if err != nil {
		return nil, err
	}
	defer h.adapter.Call("org.bluez.Adapter1.SetDiscoveryFilter", 0, map[string]interface{}{})
	if err := h.adapter.Call("org.bluez.Adapter1.StartDiscovery", 0).Err; err != nil {
		return nil, err
	}
	defer h.adapter.Call("org.bluez.Adapter1.StopDiscovery", 0)

	// BlueZ knows devices from before. A device in range shows itself again
	// with a new RSSI.
	known, err := h.devices()
	if err != nil {
		return nil, err
	}
	found := map[dbus.ObjectPath]classic.Device{}
	var order []dbus.ObjectPath
	add := func(path dbus.ObjectPath, props map[string]dbus.Variant) {
		dv, ok := device(props)
		if !ok {
			return
		}
		if _, seen := found[path]; !seen {
			order = append(order, path)
		}
		found[path] = dv
	}

	end := time.NewTimer(d)
	defer end.Stop()
	for {
		select {
		case <-end.C:
			out := make([]classic.Device, 0, len(order))
			for _, p := range order {
				out = append(out, found[p])
			}
			return out, nil
		case sig := <-signal:
			switch sig.Name {
			case "org.freedesktop.DBus.ObjectManager.InterfacesAdded":
				// It comes from the object manager at /, with the new path first.
				if len(sig.Body) < 2 {
					continue
				}
				path, _ := sig.Body[0].(dbus.ObjectPath)
				if !h.ours(path) {
					continue
				}
				ifaces, _ := sig.Body[1].(map[string]map[string]dbus.Variant)
				if props, ok := ifaces["org.bluez.Device1"]; ok {
					known[path] = props
					add(path, props)
				}
			case "org.freedesktop.DBus.Properties.PropertiesChanged":
				if len(sig.Body) < 2 || sig.Body[0] != "org.bluez.Device1" || !h.ours(sig.Path) {
					continue
				}
				changes, _ := sig.Body[1].(map[string]dbus.Variant)
				if _, ok := changes["RSSI"]; !ok {
					continue
				}
				props := known[sig.Path]
				if props == nil {
					props = map[string]dbus.Variant{}
					known[sig.Path] = props
				}
				for k, v := range changes {
					props[k] = v
				}
				add(sig.Path, props)
			}
		}
	}
}

// devices returns the properties of the devices that BlueZ knows on this
// adapter.
func (h *Host) devices() (map[dbus.ObjectPath]map[string]dbus.Variant, error) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := h.bus.Object("org.bluez", "/").Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objs)
	if err != nil {
		return nil, err
	}
	out := map[dbus.ObjectPath]map[string]dbus.Variant{}
	for path, ifaces := range objs {
		if props, ok := ifaces["org.bluez.Device1"]; ok && h.ours(path) {
			out[path] = props
		}
	}
	return out, nil
}

// ours reports whether path is below the adapter.
func (h *Host) ours(path dbus.ObjectPath) bool {
	return strings.HasPrefix(string(path), string(h.adapter.Path())+"/")
}

// device makes a Device from the properties of a BlueZ device. Only a device
// with a class of device is BR/EDR.
func device(props map[string]dbus.Variant) (classic.Device, bool) {
	var dv classic.Device
	class, ok := props["Class"].Value().(uint32)
	if !ok {
		return dv, false
	}
	s, _ := props["Address"].Value().(string)
	a, err := classic.ParseAddr(s)
	if err != nil {
		return dv, false
	}
	dv.Addr, dv.Class = a, class
	dv.Name, _ = props["Name"].Value().(string)
	if rssi, ok := props["RSSI"].Value().(int16); ok {
		dv.RSSI = int8(max(min(rssi, 127), -128))
	}
	return dv, true
}

// devicePath is the object path of the device at a on this adapter.
func (h *Host) devicePath(a classic.Addr) dbus.ObjectPath {
	return h.adapter.Path() + "/dev_" + dbus.ObjectPath(strings.ReplaceAll(a.String(), ":", "_"))
}

// Pair pairs with the device at a. BlueZ must know the device, so find it by
// Inquiry first. Pairing uses the default agent of BlueZ.
func (h *Host) Pair(a classic.Addr) error {
	dev := h.bus.Object("org.bluez", h.devicePath(a))
	err := dev.Call("org.bluez.Device1.Pair", 0).Err
	if e, ok := err.(dbus.Error); ok && e.Name == "org.bluez.Error.AlreadyExists" {
		return nil
	}
	return err
}

// Paired reports whether BlueZ keeps a pairing with a.
func (h *Host) Paired(a classic.Addr) bool {
	v, err := h.bus.Object("org.bluez", h.devicePath(a)).GetProperty("org.bluez.Device1.Paired")
	if err != nil {
		return false
	}
	paired, _ := v.Value().(bool)
	return paired
}

// Forget removes the device at a and its pairing from BlueZ.
func (h *Host) Forget(a classic.Addr) error {
	return h.adapter.Call("org.bluez.Adapter1.RemoveDevice", 0, h.devicePath(a)).Err
}
