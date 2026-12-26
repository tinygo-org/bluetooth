//go:build !baremetal

// Some documentation for the BlueZ D-Bus interface:
// https://git.kernel.org/pub/scm/bluetooth/bluez.git/tree/doc

package bluetooth

import (
	"errors"
	"fmt"
	"sync"

	"github.com/godbus/dbus/v5"

	"tinygo.org/x/bluetooth/classic/bluez"
)

const defaultAdapter = "hci0"

var _ BLEAdapter = (*Adapter)(nil)

type Adapter struct {
	id                   string
	scanCancelChan       chan struct{}
	bus                  *dbus.Conn
	bluez                dbus.BusObject // object at /
	adapter              dbus.BusObject // object at /org/bluez/hciX
	address              string
	defaultAdvertisement *Advertisement

	connectHandler func(device Device, state ConnectionState)

	classic *bluez.Host
}

// NewAdapter creates a new Adapter with the given ID.
//
// Make sure to call Enable() before using it to initialize the adapter.
func NewAdapter(id string) *Adapter {
	return &Adapter{
		id:             id,
		connectHandler: func(device Device, state ConnectionState) {},
	}
}

// DefaultAdapter is the default adapter on the system. On Linux, it is the
// first adapter available.
//
// Make sure to call Enable() before using it to initialize the adapter.
var DefaultAdapter = NewAdapter(defaultAdapter)

var (
	systemBusLock sync.Mutex
	systemBusConn *dbus.Conn
)

// systemBus returns a shared system bus connection like dbus.SystemBus, but one that delivers signals in order.
// The default godbus signal handler can reorder them, see https://github.com/godbus/dbus/blob/v5.1.0/default_handler.go#L320-L337
func systemBus() (*dbus.Conn, error) {
	systemBusLock.Lock()
	defer systemBusLock.Unlock()
	if systemBusConn != nil && systemBusConn.Connected() {
		return systemBusConn, nil
	}
	conn, err := dbus.ConnectSystemBus(dbus.WithSignalHandler(dbus.NewSequentialSignalHandler()))
	if err != nil {
		return nil, err
	}
	systemBusConn = conn
	return conn, nil
}

// Enable configures the BLE stack. It must be called before any
// Bluetooth-related calls (unless otherwise indicated).
func (a *Adapter) Enable() (err error) {
	bus, err := systemBus()
	if err != nil {
		return err
	}
	a.bus = bus
	a.bluez = a.bus.Object("org.bluez", dbus.ObjectPath("/"))
	a.adapter = a.bus.Object("org.bluez", dbus.ObjectPath("/org/bluez/"+a.id))
	addr, err := a.adapter.GetProperty("org.bluez.Adapter1.Address")
	if err != nil {
		if err, ok := err.(dbus.Error); ok && err.Name == "org.freedesktop.DBus.Error.UnknownObject" {
			return fmt.Errorf("bluetooth: adapter %s does not exist", a.adapter.Path())
		}
		return fmt.Errorf("could not activate BlueZ adapter: %w", err)
	}
	addr.Store(&a.address)

	return nil
}

// Reset clears BlueZ state so a subsequent Enable() rebuilds it.
// Mostly a no-op on Linux; provided for interface symmetry.
func (a *Adapter) Reset() error {
	a.bus = nil
	a.bluez = nil
	a.adapter = nil
	a.address = ""
	a.scanCancelChan = nil
	return nil
}

func (a *Adapter) Address() (MACAddress, error) {
	if a.address == "" {
		return MACAddress{}, errors.New("adapter not enabled")
	}
	mac, err := ParseMAC(a.address)
	if err != nil {
		return MACAddress{}, err
	}
	return MACAddress{MAC: mac}, nil
}
