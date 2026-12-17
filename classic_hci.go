//go:build cyw43439 || hci || (espradio && esp32)

package bluetooth

import (
	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
)

// Classic returns the Bluetooth Classic (BR/EDR) host on the controller of
// the adapter. Call Enable first. Set the fields of the host, then call its
// Init. The controller must support BR/EDR, as the CYW43439 does. Later calls
// return the same host and ignore keys. Without a successful Enable, the host
// returns hcihost.ErrNoController.
func (a *Adapter) Classic(keys classic.KeyStore) *hcihost.Host {
	if a.classic != nil {
		return a.classic
	}
	h := hcihost.New(a.hci, keys)
	if a.hci != nil {
		a.classic = h
	}
	return h
}
