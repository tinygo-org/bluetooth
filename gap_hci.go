//go:build hci || ninafw || cyw43439 || espradio || arduino_uno_r4_wifi

package bluetooth

import (
	"context"
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/hci"
)

const defaultMTU = 23

var (
	ErrConnect    = errors.New("bluetooth: could not connect")
	errConnecting = errors.New("bluetooth: a connection attempt is already in progress")
)

const (
	ADTypeLimitedDiscoverable    = 0x01
	ADTypeGeneralDiscoverable    = 0x02
	ADTypeFlagsBREDRNotSupported = 0x04

	ADFlags                          = 0x01
	ADIncompleteAdvertisedService16  = 0x02
	ADCompleteAdvertisedService16    = 0x03
	ADIncompleteAdvertisedService128 = 0x06
	ADCompleteAdvertisedService128   = 0x07
	ADShortLocalName                 = 0x08
	ADCompleteLocalName              = 0x09
	ADServiceData                    = 0x16
	ADManufacturerData               = 0xFF
)

// Scan starts a BLE scan.
func (a *Adapter) Scan(callback func(*Adapter, ScanResult)) error {
	if a.scanning {
		return errScanning
	}

	if err := a.hci.LESetScanEnable(false, true); err != nil {
		return err
	}

	// Active scanning transmits, so the controller needs to know which of our
	// own addresses to put in the SCAN_REQ.
	localRandom := uint8(0)
	if a.hci.Address().IsRandom() {
		localRandom = GAPAddressTypeRandomStatic
	}

	// scan every 80ms, for 30ms
	if err := a.hci.LESetScanParameters(a.scanType.hciValue(), 0x0080, 0x0030, localRandom, 0x00); err != nil {
		return err
	}

	a.scanning = true

	// scan with duplicates
	if err := a.hci.LESetScanEnable(true, false); err != nil {
		return err
	}

	lastUpdate := time.Now().UnixNano()

	// The event loop queues the reports. The callback runs here, so that it
	// can call StopScan or other commands.
	var rep hci.AdvertisementReport
	for {
		if !a.hci.NextAdvertisement(&rep) {
			if !a.scanning {
				return nil
			}

			if debug && (time.Now().UnixNano()-lastUpdate)/int64(time.Second) > 1 {
				println("still scanning...")
				lastUpdate = time.Now().UnixNano()
			}

			time.Sleep(5 * time.Millisecond)
			continue
		}

		if !a.scanning {
			continue
		}

		adf := AdvertisementFields{}
		if rep.DataLen > 31 {
			if debug {
				println("eirLength too long")
			}
			continue
		}

		rp := rawAdvertisementPayload{len: rep.DataLen}
		copy(rp.data[:], rep.Data[:rep.DataLen])
		if rp.LocalName() != "" {
			adf.LocalName = rp.LocalName()
		}

		// Complete List of 16-bit Service Class UUIDs
		if b := rp.findField(0x03); len(b) > 0 {
			for i := 0; i < len(b)/2; i++ {
				uuid := uint16(b[i*2]) | (uint16(b[i*2+1]) << 8)
				adf.ServiceUUIDs = append(adf.ServiceUUIDs, New16BitUUID(uuid))
			}
		}
		// Incomplete List of 16-bit Service Class UUIDs
		if b := rp.findField(0x02); len(b) > 0 {
			for i := 0; i < len(b)/2; i++ {
				uuid := uint16(b[i*2]) | (uint16(b[i*2+1]) << 8)
				adf.ServiceUUIDs = append(adf.ServiceUUIDs, New16BitUUID(uuid))
			}
		}

		// Complete List of 128-bit Service Class UUIDs
		if b := rp.findField(0x07); len(b) > 0 {
			for i := 0; i < len(b)/16; i++ {
				var uuid [16]byte
				copy(uuid[:], b[i*16:i*16+16])
				adf.ServiceUUIDs = append(adf.ServiceUUIDs, NewUUID(uuid))
			}
		}

		// Incomplete List of 128-bit Service Class UUIDs
		if b := rp.findField(0x06); len(b) > 0 {
			for i := 0; i < len(b)/16; i++ {
				var uuid [16]byte
				copy(uuid[:], b[i*16:i*16+16])
				adf.ServiceUUIDs = append(adf.ServiceUUIDs, NewUUID(uuid))
			}
		}

		// service data
		sd := rp.ServiceData()
		if len(sd) > 0 {
			adf.ServiceData = append(adf.ServiceData, sd...)
		}

		// manufacturer data
		md := rp.ManufacturerData()
		if len(md) > 0 {
			adf.ManufacturerData = append(adf.ManufacturerData, md...)
		}

		random := rep.AddressType == GAPAddressTypeRandomStatic

		callback(a, ScanResult{
			Address: Address{
				NewMACAddress(makeAddress(rep.Address), random),
			},
			RSSI:     int16(rep.RSSI),
			Directed: rep.Type == 0x01,
			AdvertisementPayload: &advertisementFields{
				AdvertisementFields: adf,
			},
		})
	}
}

func (a *Adapter) StopScan() error {
	if !a.scanning {
		return errNotScanning
	}

	if err := a.hci.LESetScanEnable(false, false); err != nil {
		return err
	}

	a.scanning = false

	return nil
}

// Address contains a Bluetooth MAC address.
type Address struct {
	MACAddress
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
	if debug {
		println("Connect")
	}

	peerRandom := uint8(0)
	if address.IsRandom() {
		peerRandom = GAPAddressTypeRandomStatic
	}
	localRandom := uint8(0)
	if a.hci.Address().IsRandom() {
		localRandom = GAPAddressTypeRandomStatic
	}
	params = params.withDefaults()

	att := &connectAttempt{address: address}
	a.connectMu.Lock()
	if a.connectAttempt != nil {
		a.connectMu.Unlock()
		return Device{}, errConnecting
	}
	a.connectAttempt = att
	a.connectMu.Unlock()

	if err := a.hci.LECreateConn(0x0060, // interval
		0x0030,                       // window
		0x00,                         // initiatorFilter
		peerRandom,                   // peerBdaddrType
		makeNINAAddress(address.MAC), // peerBdaddr
		localRandom,                  // ownBdaddrType
		uint16(params.MinInterval/2), // minInterval
		uint16(params.MaxInterval/2), // maxInterval
		0x0000,                       // latency
		uint16(params.Timeout/16),    // supervisionTimeout
		0x0004,                       // minCeLength
		0x0006); err != nil {         // maxCeLength

		a.endConnect(att)
		if err == hci.ErrCommandFailed {
			return Device{}, ErrConnect
		}
		return Device{}, err
	}

	// Keep the attempt until the cancel completes, so its event cannot reach a
	// later Connect. See Core v5.4 Vol 4 Part E section 7.8.13.
	var cancelErr error
	if !a.waitConnect(att, params.ConnectionTimeout.Duration()) {
		cancelErr = a.hci.LECancelConn()
		if cancelErr == nil {
			a.waitConnect(att, connectCancelTimeout)
		}
	}

	// The connection may have completed before the cancel took effect.
	if d := a.endConnect(att); d.deviceInternal != nil {
		return d, nil
	}
	if cancelErr != nil {
		return Device{}, cancelErr
	}

	return Device{}, ErrConnect
}

// connectCancelTimeout is how long Connect waits for the connection complete
// event that follows LE Create Connection Cancel.
const connectCancelTimeout = time.Second

// waitConnect waits until the event loop hands over the result of Connect, and
// reports whether it did.
func (a *Adapter) waitConnect(att *connectAttempt, timeout time.Duration) bool {
	start := time.Now()
	for {
		a.connectMu.Lock()
		done := att.done
		a.connectMu.Unlock()

		if done || time.Since(start) >= timeout {
			return done
		}

		time.Sleep(5 * time.Millisecond)
	}
}

// endConnect ends an attempt and returns its device. The device is zero when
// the attempt failed or the link dropped before Connect took it.
func (a *Adapter) endConnect(att *connectAttempt) Device {
	a.connectMu.Lock()
	if a.connectAttempt == att {
		a.connectAttempt = nil
	}
	d := att.device
	a.connectMu.Unlock()

	if d.deviceInternal == nil || a.findConnection(d.handle).deviceInternal != d.deviceInternal {
		return Device{}
	}

	return d
}

type notificationRegistration struct {
	handle   uint16
	callback func([]byte)
}

var _ GAPDevice = Device{}

// Device is a connection to a remote peripheral.
type Device struct {
	Address Address
	*deviceInternal
}

type deviceInternal struct {
	adapter *Adapter
	handle  uint16
	mtu     uint16
	role    Role

	notificationRegistrations []notificationRegistration
}

// Disconnect from the BLE device. The event loop forgets the device when the
// disconnect completes.
func (d Device) Disconnect() error {
	if debug {
		println("Disconnect")
	}

	return d.adapter.hci.Disconnect(d.handle)
}

// SetDataLength asks the controller to send link layer payloads of up to
// txOctets bytes, from 27 to 251, on this connection. A txTime of 0 asks for
// the longest transmit time, so that the payload length also holds on the
// coded PHY. The peer and the controller may settle on less.
func (d Device) SetDataLength(txOctets, txTime uint16) error {
	if txTime == 0 {
		txTime = 0x4290
	}

	return d.adapter.hci.LESetDataLength(d.handle, txOctets, txTime)
}

// Role returns the role of the local device in this connection.
func (d Device) Role() Role {
	if d.deviceInternal == nil {
		return RoleUnknown
	}

	return d.role
}

func (d Device) Connected() (bool, error) {
	return false, errNotYetImplmented
}

// RequestConnectionParams requests a different connection latency and timeout
// of the given device connection. Fields that are unset will be left alone.
// Whether or not the device will actually honor this, depends on the device and
// on the specific parameters.
//
// On NINA, this call hasn't been implemented yet.
func (d Device) RequestConnectionParams(params ConnectionParams) error {
	return nil
}

func (d Device) findNotificationRegistration(handle uint16) *notificationRegistration {
	for _, n := range d.notificationRegistrations {
		if n.handle == handle {
			return &n
		}
	}

	return nil
}

func (d Device) addNotificationRegistration(handle uint16, callback func([]byte)) {
	d.notificationRegistrations = append(d.notificationRegistrations,
		notificationRegistration{
			handle:   handle,
			callback: callback,
		})
}

func (d Device) startNotifications() {
	d.adapter.startNotifications()
}

var defaultAdvertisement Advertisement

// Advertisement encapsulates a single advertisement instance.
type Advertisement struct {
	adapter *Adapter

	advertisementType  AdvertisingType
	interval           uint16
	advData            rawAdvertisementPayload
	scanResponseData   rawAdvertisementPayload
	genericServiceInit bool

	// mu guards the fields below. advertising is true from Start until Stop,
	// also while a connection pauses the advertisement.
	mu              sync.Mutex
	advertising     bool
	keepAdvertising bool
}

// DefaultAdvertisement returns the default advertisement instance but does not
// configure it.
func (a *Adapter) DefaultAdvertisement() *Advertisement {
	if defaultAdvertisement.adapter == nil {
		defaultAdvertisement.adapter = a
	}

	return &defaultAdvertisement
}

// Configure this advertisement. While it is running, only the advertising and
// scan response data change. The type and interval apply at the next Start.
func (a *Advertisement) Configure(options AdvertisementOptions) error {
	var advData, scanResponseData rawAdvertisementPayload
	if err := buildHCIPayloads(options, &advData, &scanResponseData); err != nil {
		return err
	}

	// The controller uses new data in the next advertising events, so it can
	// change without a stop. See Core v5.4 Vol 4 Part E sections 7.8.7 and 7.8.8.
	a.mu.Lock()
	advertising := a.advertising
	a.keepAdvertising = options.KeepAdvertising
	a.mu.Unlock()
	if advertising {
		if err := a.adapter.hci.LESetAdvertisingData(advData.Bytes()); err != nil {
			return err
		}
		if err := a.adapter.hci.LESetScanResponseData(scanResponseData.Bytes()); err != nil {
			return err
		}
	}
	a.advData = advData
	a.scanResponseData = scanResponseData

	a.advertisementType = options.AdvertisementType
	if options.Interval == 0 {
		// Pick an advertisement interval recommended by Apple (section 35.5
		// Advertising Interval):
		// https://developer.apple.com/accessories/Accessory-Design-Guidelines.pdf
		options.Interval = NewDuration(152500 * time.Microsecond) // 152.5ms
	}
	a.interval = uint16(options.Interval)

	if !a.genericServiceInit {
		name := options.LocalName
		if name == "" {
			name = options.ScanResponse.LocalName
		}
		appearance := options.Appearance
		if appearance == 0 {
			appearance = 0x0540 // Generic Sensor
		}
		a.configureGenericServices(name, appearance)
	}

	return nil
}

// Start advertisement. May only be called after it has been configured.
func (a *Advertisement) Start() error {
	typ := uint8(a.advertisementType)

	localRandom := uint8(0)
	if a.adapter.hci.Address().IsRandom() {
		localRandom = GAPAddressTypeRandomStatic
	}

	if err := a.adapter.hci.LESetAdvertisingParameters(a.interval, a.interval,
		typ, localRandom, 0x00, [6]byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00}, 0x07, 0); err != nil {
		return err
	}

	if err := a.adapter.hci.LESetAdvertisingData(a.advData.Bytes()); err != nil {
		return err
	}

	if err := a.adapter.hci.LESetScanResponseData(a.scanResponseData.Bytes()); err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if err := a.adapter.hci.LESetAdvertiseEnable(true); err != nil {
		return err
	}
	a.advertising = true

	return nil
}

// connectionChanged continues an advertisement that a connection paused. It
// does nothing when the advertisement is not started. It does not wait for the
// controller, so the event loop can call it.
func (a *Advertisement) connectionChanged(room, connected bool, role Role) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !a.advertising || !resumeAdvertising(a.keepAdvertising, room, connected, role) {
		return nil
	}

	return a.adapter.hci.LESetAdvertiseEnable(true)
}

// Stop advertisement. May only be called after it has been started.
func (a *Advertisement) Stop() error {
	a.mu.Lock()
	a.advertising = false
	err := a.adapter.hci.LESetAdvertiseEnable(false)
	a.mu.Unlock()
	if err != nil {
		return err
	}

	a.adapter.att.ClearLocalData()
	return nil
}

// configureGenericServices adds the Generic Access and Generic Attribute services that are
// required by the Bluetooth specification.
// Note that once these services are added, they cannot be removed or changed.
func (a *Advertisement) configureGenericServices(name string, appearance uint16) {
	if a.genericServiceInit {
		return
	}

	a.adapter.AddService(
		&Service{
			UUID: ServiceUUIDGenericAccess,
			Characteristics: []CharacteristicConfig{
				{
					UUID:  CharacteristicUUIDDeviceName,
					Flags: CharacteristicReadPermission,
					Value: []byte(name),
				},
				{
					UUID:  CharacteristicUUIDAppearance,
					Flags: CharacteristicReadPermission,
					Value: []byte{byte(appearance & 0xff), byte(appearance >> 8)},
				},
			},
		})
	a.adapter.AddService(
		&Service{
			UUID: ServiceUUIDGenericAttribute,
			Characteristics: []CharacteristicConfig{
				{
					UUID:  CharacteristicUUIDServiceChanged,
					Flags: CharacteristicIndicatePermission,
				},
			},
		})
	a.genericServiceInit = true
}

// SetTxPower sets the radio transmit power for advertising, in dBm.
// This HCI adapter does not give this control, so it is not supported.
func (a *Advertisement) SetTxPower(dbm int8) error {
	return errNotSupported
}
