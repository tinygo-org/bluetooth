//go:build (softdevice && s113v7) || (softdevice && s132v6) || (softdevice && s140v6) || (softdevice && s140v7)

package bluetooth

// This file defines the SoftDevice adapter for all nrf52-series chips.

/*
#include "nrf_sdm.h"
#include "nrf_nvic.h"
#include "nrf_soc.h"
#include "ble.h"
#include "ble_gap.h"
#include "ble_gatt.h"

void assertHandler(void);
*/
import "C"

import (
	"machine"
	"runtime/volatile"
	"unsafe"
)

// connCfgTag selects the connection config set in enable.
const connCfgTag = 1

// attMTU is the largest ATT MTU, so that a 251 byte link layer PDU can be
// filled. See Core v5.4 Vol 3 Part A 3.1.
const attMTU = 247

// connConfig is a connection config. mtu is the largest ATT MTU, eventLength
// is in 1.25 ms units, and txQueue is how many notifications can wait to be sent.
type connConfig struct {
	mtu         uint16
	eventLength uint16
	txQueue     uint8
}

// connConfigs are tried in order until the SoftDevice RAM fits one. The first
// sends several 251 byte PDUs per event, the last is the SoftDevice default.
var connConfigs = [...]connConfig{
	{attMTU, 12, 8},
	{C.BLE_GATT_ATT_MTU_DEFAULT, C.BLE_GAP_EVENT_LENGTH_DEFAULT, C.BLE_GATTS_HVN_TX_QUEUE_SIZE_DEFAULT},
}

// maxMTU is the largest ATT MTU of the config that was enabled.
var maxMTU uint16 = C.BLE_GATT_ATT_MTU_DEFAULT

// eventBufExtra is the space after ble_evt_t for event data, as in
// BLE_EVT_LEN_MAX in ble.h.
const eventBufExtra = (attMTU - 1) / 4 * unsafe.Sizeof(C.ble_gattc_service_t{})

// connMTU is the ATT MTU of the current connection.
var connMTU = volatile.Register16{C.BLE_GATT_ATT_MTU_DEFAULT}

// exchangeMTU replies to an MTU request from the peer.
func exchangeMTU(connHandle C.uint16_t, clientMTU C.uint16_t) {
	C.sd_ble_gatts_exchange_mtu_reply(connHandle, C.uint16_t(maxMTU))
	connMTU.Set(min(uint16(clientMTU), maxMTU))
}

//export assertHandler
func assertHandler() {
	println("SoftDevice assert")
}

var clockConfigXtal C.nrf_clock_lf_cfg_t = C.nrf_clock_lf_cfg_t{
	source:       C.NRF_CLOCK_LF_SRC_XTAL,
	rc_ctiv:      0,
	rc_temp_ctiv: 0,
	accuracy:     C.NRF_CLOCK_LF_ACCURACY_250_PPM,
}

//go:extern __app_ram_base
var appRAMBase [0]uint32

func (a *Adapter) enable() error {
	// A larger config needs more SoftDevice RAM than some linker scripts
	// reserve, so fall back to smaller ones.
	var errCode C.uint32_t
	for _, cfg := range connConfigs {
		errCode = enableSoftDevice(cfg)
		if errCode != 0x0004 { // NRF_ERROR_NO_MEM
			break
		}
		C.sd_softdevice_disable()
	}
	return makeError(errCode)
}

// enableSoftDevice enables the SoftDevice and its BLE stack with cfg.
func enableSoftDevice(cfg connConfig) C.uint32_t {
	var clockConfig *C.nrf_clock_lf_cfg_t
	if machine.HasLowFrequencyCrystal {
		clockConfig = &clockConfigXtal
	}
	errCode := C.sd_softdevice_enable(clockConfig, C.nrf_fault_handler_t(C.assertHandler))
	if errCode != 0 {
		return errCode
	}

	appRAMBase := C.uint32_t(uintptr(unsafe.Pointer(&appRAMBase)))
	var gapCfg C.ble_cfg_t
	gapConn := gapCfg.unionfield_conn_cfg()
	gapConn.conn_cfg_tag = connCfgTag
	gap := gapConn.params.unionfield_gap_conn_cfg()
	gap.conn_count = C.BLE_GAP_CONN_COUNT_DEFAULT
	gap.event_length = C.uint16_t(cfg.eventLength)
	errCode = C.sd_ble_cfg_set(C.BLE_CONN_CFG_GAP, &gapCfg, appRAMBase)
	if errCode != 0 {
		return errCode
	}

	var gattCfg C.ble_cfg_t
	gattConn := gattCfg.unionfield_conn_cfg()
	gattConn.conn_cfg_tag = connCfgTag
	gattConn.params.unionfield_gatt_conn_cfg().att_mtu = C.uint16_t(cfg.mtu)
	errCode = C.sd_ble_cfg_set(C.BLE_CONN_CFG_GATT, &gattCfg, appRAMBase)
	if errCode != 0 {
		return errCode
	}

	var gattsCfg C.ble_cfg_t
	gattsConn := gattsCfg.unionfield_conn_cfg()
	gattsConn.conn_cfg_tag = connCfgTag
	gattsConn.params.unionfield_gatts_conn_cfg().hvn_tx_queue_size = C.uint8_t(cfg.txQueue)
	errCode = C.sd_ble_cfg_set(C.BLE_CONN_CFG_GATTS, &gattsCfg, appRAMBase)
	if errCode != 0 {
		return errCode
	}

	errCode = C.sd_ble_enable(&appRAMBase)
	if errCode == 0 {
		maxMTU = cfg.mtu
	}
	return errCode
}

// EnableDCSupply turns the DC/DC converter of a stage on or off, after Enable.
// It lowers the current, but the board must have an inductor for that stage.
// See nRF52840 Product Specification v1.11 section 5.4, Power management.
func (a *Adapter) EnableDCSupply(stage DCSupplyStage, enable bool) error {
	switch stage {
	case DCSupplyMain:
		mode := C.uint8_t(C.NRF_POWER_DCDC_DISABLE)
		if enable {
			mode = C.uint8_t(C.NRF_POWER_DCDC_ENABLE)
		}
		return makeError(C.sd_power_dcdc_mode_set(mode))
	case DCSupplyHighVoltage:
		return setDCSupplyHighVoltage(enable)
	default:
		return errNotSupported
	}
}

func (a *Adapter) Address() (MACAddress, error) {
	var addr C.ble_gap_addr_t
	errCode := C.sd_ble_gap_addr_get(&addr)
	if errCode != 0 {
		return MACAddress{}, Error(errCode)
	}
	return MACAddress{MAC: makeAddress(addr.addr)}, nil
}

// Convert a C.ble_gap_addr_t to a MACAddress struct.
func makeMACAddress(addr C.ble_gap_addr_t) MACAddress {
	return NewMACAddress(makeAddress(addr.addr), addr.bitfield_addr_type() != 0)
}

// Always let the BLE stack pick the right PHY.
var phyUpdateResponse = C.ble_gap_phys_t{
	tx_phys: C.BLE_GAP_PHY_AUTO,
	rx_phys: C.BLE_GAP_PHY_AUTO,
}
