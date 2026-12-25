//go:build softdevice

package bluetooth

/*
#include "ble_gap.h"
*/
import "C"

var _ GAPDevice = Device{}

// Device is a connection to a remote peripheral or central.
type Device struct {
	Address Address

	connectionHandle C.uint16_t
	role             Role
}

// Role returns the role of the local device in this connection.
func (d Device) Role() Role {
	return d.role
}
