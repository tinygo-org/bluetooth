//go:build cyw43439

package bluetooth

import (
	"io"
	"machine"

	"log/slog"

	"github.com/soypat/cyw43439"

	"tinygo.org/x/bluetooth/hci"
)

const maxConnections = 1

var _ BLEAdapter = (*Adapter)(nil)

// Adapter represents a SPI connection to the HCI controller on an attached CYW4349 module.
type Adapter struct {
	hciAdapter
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
		connectedDevices: make([]Device, 0, maxConnections),
	},
}

// Enable configures the BLE stack. It must be called before any
// Bluetooth-related calls (unless otherwise indicated).
func (a *Adapter) Enable() error {
	if debug {
		println("Initializing CYW43439 device")
	}

	dev := cyw43439.NewPicoWDevice()
	cfg := cyw43439.DefaultBluetoothConfig()
	if debug {
		cfg.Logger = slog.New(slog.NewTextHandler(machine.USBCDC, &slog.HandlerOptions{
			Level: slog.LevelDebug - 2,
		}))
	}

	err := dev.Init(cfg)
	if err != nil {
		if debug {
			println("Error initializing CYW43439 device", err.Error())
		}
		return err
	}

	rw, err := dev.HCIReadWriter()
	if err != nil {
		return err
	}
	transport := &hciSPI{dev: dev, rw: rw}

	a.initStack(transport)
	a.hci.SetMaxACLLength(cyw43439MaxACL)
	if debug {
		println("Enabling CYW43439 device")
	}

	a.enable()

	if debug {
		println("Enabled CYW43439 device")
	}

	return nil
}

// cyw43439MaxACL fits an ACL packet with its 5 byte header and the 4 byte SDIO
// header in the 256 byte write buffer of the driver. See hci_write in
// github.com/soypat/cyw43439 bluetooth.go.
const cyw43439MaxACL = 247

// Reset is a no-op on CYW43439. Provided for interface symmetry.
func (a *Adapter) Reset() error {
	return nil
}

var _ hci.Transport = (*hciSPI)(nil)

type hciSPI struct {
	dev *cyw43439.Device
	rw  io.ReadWriter
}

func (h *hciSPI) StartRead() {
}

func (h *hciSPI) EndRead() {
}

func (h *hciSPI) Buffered() int {
	return h.dev.BufferedHCI()
}

// HCIReadWriter allocates, so Enable takes it once.
func (h *hciSPI) Read(buf []byte) (int, error) {
	return h.rw.Read(buf)
}

func (h *hciSPI) Write(buf []byte) (int, error) {
	return h.rw.Write(buf)
}
