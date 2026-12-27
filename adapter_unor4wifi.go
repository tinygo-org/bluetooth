//go:build arduino_uno_r4_wifi && !hci_uart

package bluetooth

import (
	"machine"

	"tinygo.org/x/bluetooth/hci"
)

var _ BLEAdapter = (*Adapter)(nil)

// Adapter represents the HCI connection to the ESP32-S3 bridge on the Arduino
// UNO R4 WiFi over UART3.
type Adapter struct {
	hciAdapter

	transport *hci.ATTransport
}

// DefaultAdapter is the default adapter on the current system.
//
// Make sure to call Enable() before using it to initialize the adapter.
var DefaultAdapter = &Adapter{
	hciAdapter: hciAdapter{
		isDefault: true,
		connectHandler: func(device Device, state ConnectionState) {
			return
		},
		connectedDevices: make([]Device, 0, hci.MaxConnections),
	},
}

// Enable configures the BLE stack. It must be called before any
// Bluetooth-related calls (unless otherwise indicated).
func (a *Adapter) Enable() error {
	// UART3 (SCI1, P5_01/P5_02) links to the ESP32-S3 AT server at 115200 8N1.
	// See uno-r4-wifi-usb-bridge UNOR4USBBridge/UNOR4USBBridge.ino.
	uart := machine.UART3
	// Configure has no result before TinyGo 0.46. It only fails for equal pins.
	uart.Configure(machine.UARTConfig{
		TX:       machine.UART3_TX_PIN,
		RX:       machine.UART3_RX_PIN,
		BaudRate: 115200,
	})

	if a.transport == nil {
		a.transport = hci.NewATTransport(uart)
		// The ESP32-S3 shares the power supply, so it has just booted too.
		if machine.ResetReason() == machine.ResetPowerOn {
			a.transport.SetColdBoot()
		}
	}
	if err := a.transport.Open(); err != nil {
		return err
	}

	a.initStack(a.transport)
	return a.enable()
}

// Reset is a no-op on the UNO R4 WiFi bridge. Provided for interface symmetry.
func (a *Adapter) Reset() error {
	return nil
}
