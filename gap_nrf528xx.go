//go:build (softdevice && s113v7) || (softdevice && s132v6) || (softdevice && s140v6) || (softdevice && s140v7)

package bluetooth

/*
#include "ble_gap.h"
*/
import "C"

// SetDataLength asks the controller to send link layer payloads of up to
// txOctets bytes, from 27 to 251, on this connection. A txTime of 0 lets the
// SoftDevice pick the transmit time. The peer and the controller may settle on
// less.
//
// The SoftDevice caps the length at the configured ATT MTU + 4 and the event
// length. The default config allows only 27, so more returns an error.
func (d Device) SetDataLength(txOctets, txTime uint16) error {
	params := C.ble_gap_data_length_params_t{
		max_tx_octets:  C.uint16_t(txOctets),
		max_rx_octets:  C.BLE_GAP_DATA_LENGTH_AUTO,
		max_tx_time_us: C.uint16_t(txTime),
		max_rx_time_us: C.BLE_GAP_DATA_LENGTH_AUTO,
	}
	errCode := C.sd_ble_gap_data_length_update(d.connectionHandle, &params, nil)
	return makeError(errCode)
}
