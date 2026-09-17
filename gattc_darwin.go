package bluetooth

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tinygo-org/cbgo"
)

var (
	errWriteWithoutResponseTimeout = errors.New("bluetooth: write without response timed out waiting for buffer space")
	errTimeoutEnableNotifications  = errors.New("timeout on EnableNotifications")
)

var (
	_ GATTCService        = (*DeviceService)(nil)
	_ GATTCCharacteristic = (*DeviceCharacteristic)(nil)
)

// DiscoverServicesWithContext starts a service discovery procedure, abandoning
// it if ctx is cancelled. Pass a list of service UUIDs you are interested in to
// this function. Either a slice of all services is returned (of the same length
// as the requested UUIDs and in the same order), or if some services could not
// be discovered an error is returned.
//
// Passing a nil slice of UUIDs will return a complete list of services.
//
// Not yet implemented on this platform; use DiscoverServices.
func (d Device) DiscoverServicesWithContext(ctx context.Context, uuids []UUID) ([]DeviceService, error) {
	return nil, errNotYetImplmented
}

// DiscoverServices starts a service discovery procedure. Pass a list of service
// UUIDs you are interested in to this function. Either a slice of all services
// is returned (of the same length as the requested UUIDs and in the same
// order), or if some services could not be discovered an error is returned.
//
// Passing a nil slice of UUIDs will return a complete list of
// services.
func (d Device) DiscoverServices(uuids []UUID) ([]DeviceService, error) {
	cbuuids := make([]cbgo.UUID, len(uuids))
	for i, u := range uuids {
		cbuuid, err := cbgo.ParseUUID(u.String())
		if err != nil {
			return nil, err
		}
		cbuuids[i] = cbuuid
	}

	d.prph.DiscoverServices(cbuuids)

	// Keep services found by earlier calls, the delegate routes callbacks through this map.
	if d.services == nil {
		d.services = make(map[UUID]DeviceService)
	}

	// wait on channel for service discovery
	select {
	case <-d.servicesChan:
		svcs := []DeviceService{}

		if len(uuids) > 0 {
			// The caller wants to get a list of services in a specific
			// order.
			svcs = make([]DeviceService, len(uuids))
		}

		for _, dsvc := range d.prph.Services() {
			dsvcuuid, _ := ParseUUID(dsvc.UUID().String())

			// only include services that are included in the input filter
			if len(uuids) > 0 {
				for j, uuid := range uuids {
					if dsvcuuid.String() == uuid.String() {
						// One of the services we're looking for.
						svcs[j] = d.makeService(dsvcuuid, dsvc)
					}
				}
			} else {
				// The caller wants to get all services, in any order.
				svcs = append(svcs, d.makeService(dsvcuuid, dsvc))
			}
		}

		if slices.Contains(svcs, (DeviceService{})) {
			return nil, ErrServiceNotFound
		}

		return svcs, nil
	case <-time.NewTimer(10 * time.Second).C:
		return nil, errors.New("timeout on DiscoverServices")
	}
}

// uuidWrapper is a type alias for UUID so we ensure no conflicts with
// struct method of the same name.
type uuidWrapper = UUID

// Small helper to create a DeviceService object.
func (d Device) makeService(dsvcuuid uuidWrapper, dsvc cbgo.Service) DeviceService {
	if svc, ok := d.services[dsvcuuid]; ok && svc.service == dsvc {
		return svc
	}
	svc := DeviceService{
		deviceService: &deviceService{
			uuidWrapper: dsvcuuid,
			device:      d,
			service:     dsvc,
		},
	}
	// Cache the service in the device's services map, so that we can find it
	d.services[svc.uuidWrapper] = svc
	return svc
}

// DeviceService is a BLE service on a connected peripheral device.
type DeviceService struct {
	*deviceService // embdedded as pointer to enable returning by []value in DiscoverServices
}

type deviceService struct {
	uuidWrapper

	device Device

	service         cbgo.Service
	characteristics []DeviceCharacteristic
}

// UUID returns the UUID for this DeviceService.
func (s DeviceService) UUID() UUID {
	return s.uuidWrapper
}

// DiscoverCharacteristics discovers characteristics in this service. Pass a
// list of characteristic UUIDs you are interested in to this function. Either a
// list of all requested services is returned, or if some services could not be
// discovered an error is returned. If there is no error, the characteristics
// slice has the same length as the UUID slice with characteristics in the same
// order in the slice as in the requested UUID list.
//
// Passing a nil slice of UUIDs will return a complete list of
// characteristics.
func (s DeviceService) DiscoverCharacteristics(uuids []UUID) ([]DeviceCharacteristic, error) {
	cbuuids := make([]cbgo.UUID, len(uuids))
	for i, u := range uuids {
		cbuuid, err := cbgo.ParseUUID(u.String())
		if err != nil {
			return nil, err
		}
		cbuuids[i] = cbuuid
	}

	s.device.prph.DiscoverCharacteristics(cbuuids, s.service)

	// wait on channel for characteristic discovery
	select {
	case <-s.device.charsChan:
		var chars []DeviceCharacteristic
		if len(uuids) > 0 {
			// The caller wants to get a list of characteristics in a specific
			// order.
			chars = make([]DeviceCharacteristic, len(uuids))
		}
		for _, dchar := range s.service.Characteristics() {
			dcuuid, _ := ParseUUID(dchar.UUID().String())
			if len(uuids) > 0 {
				// The caller wants to get a list of characteristics in a
				// specific order. Check whether this is one of those.
				for i, uuid := range uuids {
					if chars[i] != (DeviceCharacteristic{}) {
						// To support multiple identical characteristics, we
						// need to ignore the characteristics that are already
						// found. See:
						// https://github.com/tinygo-org/bluetooth/issues/131
						continue
					}
					if dcuuid == uuid {
						// one of the characteristics we're looking for.
						chars[i] = s.makeCharacteristic(dcuuid, dchar)
						break
					}
				}
			} else {
				// The caller wants to get all characteristics, in any order.
				chars = append(chars, s.makeCharacteristic(dcuuid, dchar))
			}
		}
		for _, char := range chars {
			if char == (DeviceCharacteristic{}) {
				return nil, ErrCharacteristicNotFound
			}
		}
		return chars, nil
	case <-time.NewTimer(10 * time.Second).C:
		return nil, errors.New("timeout on DiscoverCharacteristics")
	}
}

// DiscoverCharacteristicsWithContext discovers characteristics in this service,
// abandoning the discovery if ctx is cancelled. Pass a list of characteristic
// UUIDs you are interested in to this function. Either a list of all requested
// services is returned, or if some services could not be discovered an error is
// returned.
//
// Passing a nil slice of UUIDs will return a complete list of characteristics.
//
// Not yet implemented on this platform; use DiscoverCharacteristics.
func (s DeviceService) DiscoverCharacteristicsWithContext(ctx context.Context, uuids []UUID) ([]DeviceCharacteristic, error) {
	return nil, errNotYetImplmented
}

// Small helper to create a DeviceCharacteristic object.
func (s DeviceService) makeCharacteristic(uuid UUID, dchar cbgo.Characteristic) DeviceCharacteristic {
	// Reuse the existing object so its callback and pending operations keep working.
	for _, char := range s.characteristics {
		if char.characteristic == dchar {
			return char
		}
	}
	char := DeviceCharacteristic{
		deviceCharacteristic: &deviceCharacteristic{
			uuidWrapper:    uuid,
			service:        s,
			characteristic: dchar,
		},
	}
	s.characteristics = append(s.characteristics, char)
	return char
}

// DeviceCharacteristic is a BLE characteristic on a connected peripheral
// device.
type DeviceCharacteristic struct {
	*deviceCharacteristic
}

type deviceCharacteristic struct {
	uuidWrapper

	service DeviceService

	characteristic cbgo.Characteristic
	callback       func(buf []byte)
	readChan       chan error
	writeChan      chan error
	notifyChan     chan error
}

// Permissions returns the permissions of this characteristic on the remote
// device. See Bluetooth Core Specification 6.0, Vol 3, Part G, Table 3.5.
func (c DeviceCharacteristic) Permissions() (p CharacteristicPermissions) {
	props := c.characteristic.Properties()

	// The encryption required properties also set the Notify or Indicate bit.
	// See Apple CBCharacteristicProperties.
	for _, m := range [...]struct {
		cb cbgo.CharacteristicProperties
		p  CharacteristicPermissions
	}{
		{cbgo.CharacteristicPropertyBroadcast, CharacteristicBroadcastPermission},
		{cbgo.CharacteristicPropertyRead, CharacteristicReadPermission},
		{cbgo.CharacteristicPropertyWriteWithoutResponse, CharacteristicWriteWithoutResponsePermission},
		{cbgo.CharacteristicPropertyWrite, CharacteristicWritePermission},
		{cbgo.CharacteristicPropertyNotify, CharacteristicNotifyPermission},
		{cbgo.CharacteristicPropertyIndicate, CharacteristicIndicatePermission},
		{cbgo.CharacteristicPropertyNotifyEncryptionRequired, CharacteristicNotifyPermission},
		{cbgo.CharacteristicPropertyIndicateEncryptionRequired, CharacteristicIndicatePermission},
	} {
		if props&m.cb != 0 {
			p |= m.p
		}
	}

	return p
}

// UUID returns the UUID for this DeviceCharacteristic.
func (c DeviceCharacteristic) UUID() UUID {
	return c.uuidWrapper
}

// Write replaces the characteristic value with a new value. The
// call will return after all data has been written.
func (c DeviceCharacteristic) Write(p []byte) (n int, err error) {
	c.writeChan = make(chan error)
	c.service.device.prph.WriteCharacteristic(p, c.characteristic, true)

	// wait for result
	select {
	case <-time.NewTimer(10 * time.Second).C:
		err = errors.New("timeout on Write()")
	case err = <-c.writeChan:
	}

	c.writeChan = nil
	if err != nil {
		return 0, attError(err)
	}

	return len(p), nil
}

// WriteWithContext replaces the characteristic value with a new value,
// abandoning the write if ctx is cancelled.
//
// Not yet implemented on this platform; use Write.
func (c DeviceCharacteristic) WriteWithContext(ctx context.Context, p []byte) (n int, err error) {
	return 0, errNotYetImplmented
}

// WriteWithoutResponse replaces the characteristic value with a new value. The
// call will return before all data has been written. A limited number of such
// writes can be in flight at any given time.
// If the peripheral's buffer is full, this method polls
// CanSendWriteWithoutResponse every 15ms (one BLE connection interval) until
// ready, with a 10-second timeout.
func (c DeviceCharacteristic) WriteWithoutResponse(p []byte) (int, error) {
	dev := c.service.device

	deadline := time.Now().Add(10 * time.Second)
	for !dev.prph.CanSendWriteWithoutResponse() {
		if time.Now().After(deadline) {
			return 0, errWriteWithoutResponseTimeout
		}
		time.Sleep(15 * time.Millisecond)
	}

	dev.prph.WriteCharacteristic(p, c.characteristic, false)

	return len(p), nil
}

// WriteWithoutResponseWithContext replaces the characteristic value with a new
// value, abandoning the write if ctx is cancelled. The call will return before
// all data has been written.
//
// Not yet implemented on this platform; use WriteWithoutResponse.
func (c DeviceCharacteristic) WriteWithoutResponseWithContext(ctx context.Context, p []byte) (n int, err error) {
	return 0, errNotYetImplmented
}

// EnableNotifications enables notifications in the Client Characteristic
// Configuration Descriptor (CCCD). This means that most peripherals will send a
// notification with a new value every time the value of the characteristic
// changes.
// Users may call EnableNotifications with a nil callback to disable notifications.
func (c DeviceCharacteristic) EnableNotifications(callback func(buf []byte)) error {
	c.notifyChan = make(chan error)

	if callback == nil {
		c.service.device.prph.SetNotify(false, c.characteristic)
	} else {
		c.callback = callback
		c.service.device.prph.SetNotify(true, c.characteristic)
	}

	// Wait for CoreBluetooth to confirm the notification state change.
	var err error
	select {
	case err = <-c.notifyChan:
	case <-time.After(10 * time.Second):
		err = errTimeoutEnableNotifications
	}

	c.notifyChan = nil

	if err != nil {
		c.callback = nil
		return attError(err)
	}

	// Clear callback after confirmed disable.
	if callback == nil {
		c.callback = nil
	}

	return nil
}

// GetMTU returns the MTU for the characteristic.
func (c DeviceCharacteristic) GetMTU() (uint16, error) {
	return uint16(c.service.device.prph.MaximumWriteValueLength(false)), nil
}

// Read reads the current characteristic value.
func (c *deviceCharacteristic) Read(data []byte) (n int, err error) {
	c.readChan = make(chan error)
	c.service.device.prph.ReadCharacteristic(c.characteristic)

	// wait for result
	select {
	case err := <-c.readChan:
		c.readChan = nil
		if err != nil {
			return 0, attError(err)
		}
	case <-time.NewTimer(10 * time.Second).C:
		c.readChan = nil
		return 0, errors.New("timeout on Read()")
	}

	return copyValue(data, c.characteristic.Value())
}

// ReadWithContext reads the current characteristic value, abandoning the read
// if ctx is cancelled.
//
// Not yet implemented on this platform; use Read.
func (c *deviceCharacteristic) ReadWithContext(ctx context.Context, data []byte) (n int, err error) {
	return 0, errNotYetImplmented
}
