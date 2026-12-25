package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tinygo-org/cbgo"
)

// default connection timeout
const defaultConnectionTimeout time.Duration = 10 * time.Second

// Address contains a Bluetooth address which on macOS is a UUID.
type Address struct {
	// UUID since this is macOS.
	UUID
}

// IsRandom ignored on macOS.
func (ad Address) IsRandom() bool {
	return false
}

// SetRandom ignored on macOS.
func (ad *Address) SetRandom(val bool) {
}

// Set the address
func (ad *Address) Set(val string) {
	uuid, err := ParseUUID(val)
	if err != nil {
		return
	}
	ad.UUID = uuid
}

// Scan starts a BLE scan. It is stopped by a call to StopScan. A common pattern
// is to cancel the scan when a particular device has been found.
func (a *Adapter) Scan(callback func(*Adapter, ScanResult)) (err error) {
	if callback == nil {
		return errors.New("must provide callback to Scan function")
	}

	if a.scanChan != nil {
		return errors.New("already calling Scan function")
	}

	a.peripheralFoundHandler = callback

	// Channel that will be closed when the scan is stopped.
	// Detecting whether the scan is stopped can be done by doing a non-blocking
	// read from it. If it succeeds, the scan is stopped.
	a.scanChan = make(chan error)

	a.cm.Scan(nil, &cbgo.CentralManagerScanOpts{
		AllowDuplicates: false,
	})

	// Check whether the scan is stopped. This is necessary to avoid a race
	// condition between the signal channel and the cancelScan channel when
	// the callback calls StopScan() (no new callbacks may be called after
	// StopScan is called).
	select {
	case <-a.scanChan:
		close(a.scanChan)
		a.scanChan = nil
		return nil
	}
}

// StopScan stops any in-progress scan. It can be called from within a Scan
// callback to stop the current scan. If no scan is in progress, an error will
// be returned.
func (a *Adapter) StopScan() error {
	if a.scanChan == nil {
		return errors.New("not calling Scan function")
	}

	a.scanChan <- nil
	a.cm.StopScan()

	return nil
}

var _ GAPDevice = Device{}

// Device is a connection to a remote peripheral.
type Device struct {
	Address Address

	*deviceInternal
}

type deviceInternal struct {
	delegate *peripheralDelegate

	cm   cbgo.CentralManager
	prph cbgo.Peripheral

	servicesChan chan error
	charsChan    chan error

	services map[UUID]DeviceService
}

// ConnectWithContext starts a connection attempt to the given peripheral device
// address, abandoning the attempt if ctx is cancelled.
//
// Not yet implemented on this platform; use Connect.
func (a *Adapter) ConnectWithContext(ctx context.Context, address Address, params ConnectionParams) (Device, error) {
	return Device{}, errNotYetImplmented
}

// Connect starts a connection attempt to the given peripheral device address.
func (a *Adapter) Connect(address Address, params ConnectionParams) (Device, error) {
	uuid, err := cbgo.ParseUUID(address.UUID.String())
	if err != nil {
		return Device{}, err
	}
	prphs := a.cm.RetrievePeripheralsWithIdentifiers([]cbgo.UUID{uuid})
	if len(prphs) == 0 {
		return Device{}, fmt.Errorf("Connect failed: no peer with address: %s", address.UUID.String())
	}

	timeout := defaultConnectionTimeout
	if params.ConnectionTimeout != 0 {
		timeout = params.ConnectionTimeout.Duration()
	}

	id := prphs[0].Identifier().String()
	resultCh := make(chan connectResult)

	a.connectMap.Store(id, resultCh)
	defer a.connectMap.Delete(id)

	a.cm.Connect(prphs[0], nil)
	timeoutTimer := time.NewTimer(timeout)
	var connectionError error

	for {
		// wait on channel for connect
		select {
		case res, ok := <-resultCh:
			if !ok {
				return Device{}, errors.New("Connect canceled by adapter Reset")
			}
			p := res.prph

			if res.err != nil {
				if connectionError != nil {
					return Device{}, connectionError
				}
				// CoreBluetooth may still be connecting after a stale disconnect.
				// Cancel it so it does not leave a link that no Device owns.
				a.cm.CancelConnect(prphs[0])
				return Device{}, res.err
			}

			d := Device{
				Address: address,
				deviceInternal: &deviceInternal{
					cm:           a.cm,
					prph:         p,
					servicesChan: make(chan error),
					charsChan:    make(chan error),
				},
			}

			d.delegate = &peripheralDelegate{d: d}
			p.SetDelegate(d.delegate)

			a.connectHandler(d, ConnectionState{Connected: true})

			return d, nil

		case <-timeoutTimer.C:
			// we need to cancel the connection if we have timed out ourselves
			a.cm.CancelConnect(prphs[0])

			// record an error to use when the disconnect comes through later.
			connectionError = errors.New("timeout on Connect")

			// we are not ready to return yet, we need to wait for the disconnect event to come through
			// so continue on from this case and wait for something to show up on prphCh
			continue
		}
	}
}

// Disconnect from the BLE device. This method is non-blocking and does not
// wait until the connection is fully gone.
func (d Device) Disconnect() error {
	d.cm.CancelConnect(d.prph)
	return nil
}

// Role returns the role of the local device in this connection. It is always
// the central, because a Device only comes from Connect.
func (d Device) Role() Role {
	return RoleCentral
}

// Connected returns whether the device is currently connected.
func (d Device) Connected() (bool, error) {
	return d.prph.State() == cbgo.PeripheralStateConnected, nil
}

// RequestConnectionParams requests a different connection latency and timeout
// of the given device connection. Fields that are unset will be left alone.
// Whether or not the device will actually honor this, depends on the device and
// on the specific parameters.
//
// On macOS, this call does nothing. CoreBluetooth has no API for a central to
// change the connection parameters.
func (d Device) RequestConnectionParams(params ConnectionParams) error {
	return nil
}

// SetDataLength asks for link layer payloads of up to txOctets bytes on this
// connection.
//
// CoreBluetooth has no API for it, so this returns an error.
func (d Device) SetDataLength(txOctets, txTime uint16) error {
	return errNotSupported
}

// Peripheral delegate functions

type peripheralDelegate struct {
	cbgo.PeripheralDelegateBase

	d Device
}

// DidDiscoverServices is called when the services for a Peripheral
// have been discovered.
func (pd *peripheralDelegate) DidDiscoverServices(prph cbgo.Peripheral, err error) {
	pd.d.servicesChan <- nil
}

// DidDiscoverCharacteristics is called when the characteristics for a Service
// for a Peripheral have been discovered.
func (pd *peripheralDelegate) DidDiscoverCharacteristics(prph cbgo.Peripheral, svc cbgo.Service, err error) {
	pd.d.charsChan <- nil
}

// DidUpdateValueForCharacteristic is called when the characteristic for a Service
// for a Peripheral receives a notification with a new value,
// or receives a value for a read request.
func (pd *peripheralDelegate) DidUpdateValueForCharacteristic(prph cbgo.Peripheral, chr cbgo.Characteristic, err error) {
	uuid, _ := ParseUUID(chr.UUID().String())
	svcuuid, _ := ParseUUID(chr.Service().UUID().String())

	if svc, ok := pd.d.services[svcuuid]; ok {
		for _, char := range svc.characteristics {

			if char.characteristic == chr && uuid == char.UUID() { // compare pointers
				// Reads and notifications both arrive here, so a pending read takes the update.
				// https://developer.apple.com/documentation/corebluetooth/cbperipheraldelegate/peripheral(_:didupdatevaluefor:error:)-1xyna
				if char.readChan != nil {
					char.readChan <- err
				} else if err == nil && char.callback != nil {
					char.callback(chr.Value())
				}
			}

		}

	}
}

// DidWriteValueForCharacteristic is called after the characteristic for a Service
// for a Peripheral trigger a write with response. It contains the returned error or nil.
func (pd *peripheralDelegate) DidWriteValueForCharacteristic(_ cbgo.Peripheral, chr cbgo.Characteristic, err error) {
	uuid, _ := ParseUUID(chr.UUID().String())
	svcuuid, _ := ParseUUID(chr.Service().UUID().String())

	if svc, ok := pd.d.services[svcuuid]; ok {
		for _, char := range svc.characteristics {
			if char.characteristic == chr && uuid == char.UUID() { // compare pointers
				if char.writeChan != nil {
					char.writeChan <- err
				}
			}
		}
	}
}

// DidUpdateNotificationState is called when the notification state for a characteristic
// has been updated. It reports whether enabling/disabling notifications succeeded.
func (pd *peripheralDelegate) DidUpdateNotificationState(prph cbgo.Peripheral, chr cbgo.Characteristic, err error) {
	uuid, _ := ParseUUID(chr.UUID().String())
	svcuuid, _ := ParseUUID(chr.Service().UUID().String())

	if svc, ok := pd.d.services[svcuuid]; ok {
		for _, char := range svc.characteristics {
			if char.characteristic == chr && uuid == char.UUID() {
				if char.notifyChan != nil {
					char.notifyChan <- err
				}
			}
		}
	}
}
