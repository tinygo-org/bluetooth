//go:build linux && !baremetal

package bluetooth

import (
	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/bluez"
)

// Classic returns the Bluetooth Classic (BR/EDR) host on the adapter. Call
// Enable first, then the Init of the host. BlueZ keeps the link keys, so keys
// is not used on Linux.
func (a *Adapter) Classic(keys classic.KeyStore) *bluez.Host {
	if a.classic == nil {
		a.classic = bluez.New(a.bus, a.adapter.Path())
	}
	return a.classic
}
