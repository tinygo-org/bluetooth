package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"syscall"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/saltosystems/winrt-go"
	"github.com/saltosystems/winrt-go/windows/devices/bluetooth"
	"github.com/saltosystems/winrt-go/windows/devices/bluetooth/genericattributeprofile"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"github.com/saltosystems/winrt-go/windows/storage/streams"
)

var (
	_ GATTCService        = (*DeviceService)(nil)
	_ GATTCCharacteristic = (*DeviceCharacteristic)(nil)
)

var (
	errNoWrite                   = errors.New("bluetooth: write not supported")
	errNoWriteWithoutResponse    = errors.New("bluetooth: write without response not supported")
	errWriteFailed               = errors.New("bluetooth: write failed")
	errNoRead                    = errors.New("bluetooth: read not supported")
	errReadFailed                = errors.New("bluetooth: read failed")
	errNoNotify                  = errors.New("bluetooth: notify not supported")
	errNoIndicate                = errors.New("bluetooth: indicate not supported")
	errNoNotifyOrIndicate        = errors.New("bluetooth: notify or indicate not supported")
	errInvalidNotificationMode   = errors.New("bluetooth: invalid notification mode")
	errEnableNotificationsFailed = errors.New("bluetooth: enable notifications failed")
)

type NotificationMode = genericattributeprofile.GattCharacteristicProperties

const (
	NotificationModeDisable  NotificationMode = genericattributeprofile.GattCharacteristicPropertiesNone
	NotificationModeNotify   NotificationMode = genericattributeprofile.GattCharacteristicPropertiesNotify
	NotificationModeIndicate NotificationMode = genericattributeprofile.GattCharacteristicPropertiesIndicate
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
func (d Device) DiscoverServices(filterUUIDs []UUID) ([]DeviceService, error) {
	// IAsyncOperation<GattDeviceServicesResult>
	getServicesOperation, err := d.device.GetGattServicesWithCacheModeAsync(bluetooth.BluetoothCacheModeUncached)
	if err != nil {
		return nil, err
	}
	defer getServicesOperation.Release()

	if err := awaitAsyncOperation(getServicesOperation, genericattributeprofile.SignatureGattDeviceServicesResult); err != nil {
		return nil, err
	}

	res, err := getServicesOperation.GetResults()
	if err != nil {
		return nil, err
	}

	servicesResult := (*genericattributeprofile.GattDeviceServicesResult)(res)
	defer servicesResult.Release()

	status, err := servicesResult.GetStatus()
	if err != nil {
		return nil, err
	} else if status != genericattributeprofile.GattCommunicationStatusSuccess {
		return nil, fmt.Errorf("could not retrieve device services: %w", statusError(status, servicesResult))
	}

	// IVectorView<GattDeviceService>
	servicesVector, err := servicesResult.GetServices()
	if err != nil {
		return nil, err
	}
	defer servicesVector.Release()

	// Convert services vector to array
	servicesSize, err := servicesVector.GetSize()
	if err != nil {
		return nil, err
	}

	var services []DeviceService

	if len(filterUUIDs) > 0 {
		// The caller wants to get a list of services in a specific
		// order.
		services = make([]DeviceService, len(filterUUIDs))
	}

	for i := uint32(0); i < servicesSize; i++ {
		s, err := servicesVector.GetAt(i)
		if err != nil {
			return nil, err
		}

		srv := (*genericattributeprofile.GattDeviceService)(s)
		guid, err := srv.GetUuid()
		if err != nil {
			return nil, err
		}

		serviceUuid := winRTUuidToUuid(guid)

		// only include services that are included in the input filter
		if len(filterUUIDs) > 0 {
			for j, uuid := range filterUUIDs {
				if serviceUuid.String() == uuid.String() {
					// One of the services we're looking for.
					services[j] = makeService(serviceUuid, srv, d)
					break
				}
			}
		} else {
			// The caller wants to get all services, in any order.
			services = append(services, makeService(serviceUuid, srv, d))
		}

		d.services.add(srv)
	}

	if slices.Contains(services, (DeviceService{})) {
		return nil, ErrServiceNotFound
	}

	return services, nil
}

func winRTUuidToUuid(uuid syscall.GUID) UUID {
	return NewUUID([16]byte{
		byte(uuid.Data1 >> 24),
		byte(uuid.Data1 >> 16),
		byte(uuid.Data1 >> 8),
		byte(uuid.Data1),
		byte(uuid.Data2 >> 8),
		byte(uuid.Data2),
		byte(uuid.Data3 >> 8),
		byte(uuid.Data3),
		uuid.Data4[0], uuid.Data4[1],
		uuid.Data4[2], uuid.Data4[3],
		uuid.Data4[4], uuid.Data4[5],
		uuid.Data4[6], uuid.Data4[7],
	})
}

// uuidWrapper is a type alias for UUID so we ensure no conflicts with
// struct method of the same name.
type uuidWrapper = UUID

// Small helper to create a DeviceService object.
func makeService(serviceUuid uuidWrapper, srv *genericattributeprofile.GattDeviceService, d Device) DeviceService {
	svc := DeviceService{
		deviceService: &deviceService{
			uuidWrapper: serviceUuid,
			service:     srv,
			device:      d,
		},
	}
	return svc
}

// DeviceService is a BLE service on a connected peripheral device.
type DeviceService struct {
	*deviceService
}

type deviceService struct {
	uuidWrapper

	service *genericattributeprofile.GattDeviceService
	device  Device
}

// UUID returns the UUID for this DeviceService.
func (s DeviceService) UUID() UUID {
	return s.uuidWrapper
}

// DiscoverCharacteristics discovers characteristics in this service. Pass a
// list of characteristic UUIDs you are interested in to this function. Either a
// list of all requested characteristics is returned, or if some characteristics could not be
// discovered an error is returned. If there is no error, the characteristics
// slice has the same length as the UUID slice with characteristics in the same
// order in the slice as in the requested UUID list.
//
// Passing a nil slice of UUIDs will return a complete
// list of characteristics.
func (s DeviceService) DiscoverCharacteristics(filterUUIDs []UUID) ([]DeviceCharacteristic, error) {
	getCharacteristicsOp, err := s.service.GetCharacteristicsWithCacheModeAsync(bluetooth.BluetoothCacheModeUncached)
	if err != nil {
		return nil, err
	}
	defer getCharacteristicsOp.Release()

	// IAsyncOperation<GattCharacteristicsResult>
	if err := awaitAsyncOperation(getCharacteristicsOp, genericattributeprofile.SignatureGattCharacteristicsResult); err != nil {
		return nil, err
	}

	res, err := getCharacteristicsOp.GetResults()
	if err != nil {
		return nil, err
	}

	gattCharResult := (*genericattributeprofile.GattCharacteristicsResult)(res)
	defer gattCharResult.Release()

	status, err := gattCharResult.GetStatus()
	if err != nil {
		return nil, err
	} else if status != genericattributeprofile.GattCommunicationStatusSuccess {
		return nil, fmt.Errorf("could not retrieve service characteristics: %w", statusError(status, gattCharResult))
	}

	// IVectorView<GattCharacteristic>
	charVector, err := gattCharResult.GetCharacteristics()
	if err != nil {
		return nil, err
	}
	defer charVector.Release()

	// Convert characteristics vector to array
	characteristicsSize, err := charVector.GetSize()
	if err != nil {
		return nil, err
	}

	var characteristics []DeviceCharacteristic

	if len(filterUUIDs) > 0 {
		// The caller wants to get a list of characteristics in a specific
		// order.
		characteristics = make([]DeviceCharacteristic, len(filterUUIDs))
	}

	for i := uint32(0); i < characteristicsSize; i++ {
		c, err := charVector.GetAt(i)
		if err != nil {
			return nil, err
		}

		characteristic := (*genericattributeprofile.GattCharacteristic)(c)
		guid, err := characteristic.GetUuid()
		if err != nil {
			return nil, err
		}

		characteristicUUID := winRTUuidToUuid(guid)

		properties, err := characteristic.GetCharacteristicProperties()
		if err != nil {
			return nil, err
		}

		// only include characteristics that are included in the input filter
		if len(filterUUIDs) > 0 {
			for j, uuid := range filterUUIDs {
				if characteristics[j] != (DeviceCharacteristic{}) {
					// To support multiple identical characteristics, we
					// need to ignore the characteristics that are already
					// found. See:
					// https://github.com/tinygo-org/bluetooth/issues/131
					continue
				}
				if characteristicUUID.String() == uuid.String() {
					// One of the characteristics we're looking for.
					characteristics[j] = s.makeCharacteristic(characteristicUUID, characteristic, properties)
					break
				}
			}
		} else {
			// The caller wants to get all characteristics, in any order.
			characteristics = append(characteristics, s.makeCharacteristic(characteristicUUID, characteristic, properties))
		}
	}

	if slices.Contains(characteristics, (DeviceCharacteristic{})) {
		return nil, ErrCharacteristicNotFound
	}

	return characteristics, nil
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
func (s DeviceService) makeCharacteristic(uuid UUID, characteristic *genericattributeprofile.GattCharacteristic, properties genericattributeprofile.GattCharacteristicProperties) DeviceCharacteristic {
	char := DeviceCharacteristic{
		deviceCharacteristic: &deviceCharacteristic{
			uuidWrapper:    uuid,
			service:        s,
			characteristic: characteristic,
			properties:     properties,
		},
	}
	return char
}

// DeviceCharacteristic is a BLE characteristic on a connected peripheral
// device.
type DeviceCharacteristic struct {
	*deviceCharacteristic
}

type deviceCharacteristic struct {
	uuidWrapper

	characteristic *genericattributeprofile.GattCharacteristic
	properties     genericattributeprofile.GattCharacteristicProperties

	service DeviceService

	valueChangedEventHandler      *foundation.TypedEventHandler
	valueChangedEventHandlerToken foundation.EventRegistrationToken
}

// UUID returns the UUID for this DeviceCharacteristic.
func (c DeviceCharacteristic) UUID() UUID {
	return c.uuidWrapper
}

func (c DeviceCharacteristic) Properties() uint32 {
	return uint32(c.properties)
}

// Permissions returns the permissions of this characteristic on the remote
// device. See Bluetooth Core Specification 6.0, Vol 3, Part G, Table 3.5.
func (c DeviceCharacteristic) Permissions() CharacteristicPermissions {
	return CharacteristicPermissions(c.properties) & characteristicPermissionsMask
}

// GetMTU returns the MTU for the characteristic.
func (c DeviceCharacteristic) GetMTU() (uint16, error) {
	return c.service.device.session.GetMaxPduSize()
}

// Write replaces the characteristic value with a new value. The
// call will return after all data has been written.
func (c DeviceCharacteristic) Write(p []byte) (n int, err error) {
	if c.properties&genericattributeprofile.GattCharacteristicPropertiesWrite == 0 {
		return 0, errNoWrite
	}

	return c.write(p, genericattributeprofile.GattWriteOptionWriteWithResponse)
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
// writes can be in flight at any given time. This call is also known as a
// "write command" (as opposed to a write request).
func (c DeviceCharacteristic) WriteWithoutResponse(p []byte) (n int, err error) {
	if c.properties&genericattributeprofile.GattCharacteristicPropertiesWriteWithoutResponse == 0 {
		return 0, errNoWriteWithoutResponse
	}
	return c.write(p, genericattributeprofile.GattWriteOptionWriteWithoutResponse)
}

// WriteWithoutResponseWithContext replaces the characteristic value with a new
// value, abandoning the write if ctx is cancelled. The call will return before
// all data has been written.
//
// Not yet implemented on this platform; use WriteWithoutResponse.
func (c DeviceCharacteristic) WriteWithoutResponseWithContext(ctx context.Context, p []byte) (n int, err error) {
	return 0, errNotYetImplmented
}

func (c DeviceCharacteristic) write(p []byte, mode genericattributeprofile.GattWriteOption) (n int, err error) {
	// Convert data to buffer
	writer, err := streams.NewDataWriter()
	if err != nil {
		return 0, err
	}
	defer writer.Release()

	// Add bytes to writer
	if err := writer.WriteBytes(uint32(len(p)), p); err != nil {
		return 0, err
	}

	value, err := writer.DetachBuffer()
	if err != nil {
		return 0, err
	}
	defer value.Release()

	// IAsyncOperation<GattCommunicationStatus>
	asyncOp, err := c.characteristic.WriteValueWithOptionAsync(value, mode)
	if err != nil {
		return 0, err
	}
	defer asyncOp.Release()

	if err := awaitAsyncOperation(asyncOp, genericattributeprofile.SignatureGattCommunicationStatus); err != nil {
		return 0, err
	}

	res, err := asyncOp.GetResults()
	if err != nil {
		return 0, err
	}

	status := genericattributeprofile.GattCommunicationStatus(uintptr(res))

	// Is the status success?
	if status != genericattributeprofile.GattCommunicationStatusSuccess {
		return 0, errWriteFailed
	}

	// Success
	return len(p), nil
}

// Read reads the current characteristic value.
func (c DeviceCharacteristic) Read(data []byte) (int, error) {
	if c.properties&genericattributeprofile.GattCharacteristicPropertiesRead == 0 {
		return 0, errNoRead
	}

	readOp, err := c.characteristic.ReadValueWithCacheModeAsync(bluetooth.BluetoothCacheModeUncached)
	if err != nil {
		return 0, err
	}
	defer readOp.Release()

	// IAsyncOperation<GattReadResult>
	if err := awaitAsyncOperation(readOp, genericattributeprofile.SignatureGattReadResult); err != nil {
		return 0, err
	}

	res, err := readOp.GetResults()
	if err != nil {
		return 0, err
	}

	result := (*genericattributeprofile.GattReadResult)(res)
	defer result.Release()

	// A failed read comes back as a non-success status with a nil value, not as an error.
	// https://learn.microsoft.com/en-us/uwp/api/windows.devices.bluetooth.genericattributeprofile.gattreadresult.status
	status, err := result.GetStatus()
	if err != nil {
		return 0, err
	} else if status != genericattributeprofile.GattCommunicationStatusSuccess {
		return 0, fmt.Errorf("%w: %w", errReadFailed, statusError(status, result))
	}

	buffer, err := result.GetValue()
	if err != nil {
		return 0, err
	}
	if buffer == nil {
		return 0, errReadFailed
	}
	defer buffer.Release()

	datareader, err := streams.DataReaderFromBuffer(buffer)
	if err != nil {
		return 0, err
	}
	defer datareader.Release()

	bufferlen, err := buffer.GetLength()
	if err != nil {
		return 0, err
	}

	if bufferlen == 0 {
		return 0, nil
	}

	readBuffer, err := datareader.ReadBytes(bufferlen)
	if err != nil {
		return 0, err
	}

	return copyValue(data, readBuffer)
}

// ReadWithContext reads the current characteristic value, abandoning the read
// if ctx is cancelled.
//
// Not yet implemented on this platform; use Read.
func (c DeviceCharacteristic) ReadWithContext(ctx context.Context, data []byte) (n int, err error) {
	return 0, errNotYetImplmented
}

// EnableNotifications enables notifications or indicate in the Client Characteristic
// Configuration Descriptor (CCCD). And it favors Notify over Indicate.
//
// Users may call EnableNotifications with a nil callback to disable notifications.
func (c DeviceCharacteristic) EnableNotifications(callback func(buf []byte)) error {
	var err error
	if callback == nil {
		err = c.EnableNotificationsWithMode(NotificationModeDisable, nil)
	} else if c.properties&genericattributeprofile.GattCharacteristicPropertiesNotify != 0 {
		err = c.EnableNotificationsWithMode(NotificationModeNotify, callback)
	} else if c.properties&genericattributeprofile.GattCharacteristicPropertiesIndicate != 0 {
		err = c.EnableNotificationsWithMode(NotificationModeIndicate, callback)
	} else {
		return errNoNotifyOrIndicate
	}

	if err != nil {
		return err
	}
	return nil
}

// EnableNotificationsWithMode enables notifications in the Client Characteristic
// Configuration Descriptor (CCCD). This means that most peripherals will send a
// notification with a new value every time the value of the characteristic
// changes. And you can select the disable/notify/indicate mode as you need.
func (c DeviceCharacteristic) EnableNotificationsWithMode(mode NotificationMode, callback func(buf []byte)) error {
	configValue := genericattributeprofile.GattClientCharacteristicConfigurationDescriptorValueNone
	if mode == NotificationModeDisable {
		// set to none mode, which disables notifications.
		configValue = genericattributeprofile.GattClientCharacteristicConfigurationDescriptorValueNone
	} else if mode == NotificationModeIndicate {
		if c.properties&genericattributeprofile.GattCharacteristicPropertiesIndicate == 0 {
			return errNoIndicate
		}
		// set to indicate mode
		configValue = genericattributeprofile.GattClientCharacteristicConfigurationDescriptorValueIndicate
	} else if mode == NotificationModeNotify {
		if c.properties&genericattributeprofile.GattCharacteristicPropertiesNotify == 0 {
			return errNoNotify
		}
		// set to notify mode
		configValue = genericattributeprofile.GattClientCharacteristicConfigurationDescriptorValueNotify
	} else {
		return errInvalidNotificationMode
	}

	if c.valueChangedEventHandler != nil {
		_ = c.characteristic.RemoveValueChanged(c.valueChangedEventHandlerToken)
		c.valueChangedEventHandler.Release()
		c.valueChangedEventHandler = nil
	}

	if mode != NotificationModeDisable {
		// listen value changed event
		// TypedEventHandler<GattCharacteristic,GattValueChangedEventArgs>
		guid := winrt.ParameterizedInstanceGUID(foundation.GUIDTypedEventHandler, genericattributeprofile.SignatureGattCharacteristic, genericattributeprofile.SignatureGattValueChangedEventArgs)
		valueChangedEventHandler := foundation.NewTypedEventHandler(ole.NewGUID(guid), func(instance *foundation.TypedEventHandler, sender, args unsafe.Pointer) {
			valueChangedEvent := (*genericattributeprofile.GattValueChangedEventArgs)(args)

			buf, err := valueChangedEvent.GetCharacteristicValue()
			if err != nil {
				return
			}
			defer buf.Release()

			reader, err := streams.DataReaderFromBuffer(buf)
			if err != nil {
				return
			}
			defer reader.Release()

			buflen, err := buf.GetLength()
			if err != nil {
				return
			}

			data, err := reader.ReadBytes(buflen)
			if err != nil {
				return
			}

			callback(data)
		})
		token, err := c.characteristic.AddValueChanged(valueChangedEventHandler)
		if err != nil {
			return err
		}
		c.valueChangedEventHandlerToken = token
		c.valueChangedEventHandler = valueChangedEventHandler
	}

	writeOp, err := c.characteristic.WriteClientCharacteristicConfigurationDescriptorAsync(configValue)
	if err != nil {
		return err
	}
	defer writeOp.Release()

	// IAsyncOperation<GattCommunicationStatus>
	if err := awaitAsyncOperation(writeOp, genericattributeprofile.SignatureGattCommunicationStatus); err != nil {
		return err
	}

	res, err := writeOp.GetResults()
	if err != nil {
		return err
	}

	result := genericattributeprofile.GattCommunicationStatus(uintptr(res))

	if result != genericattributeprofile.GattCommunicationStatusSuccess {
		return errEnableNotificationsFailed
	}

	return nil
}

// protocolErrorResult is a GATT result that has the ATT error code of a ProtocolError status.
type protocolErrorResult interface {
	GetProtocolError() (*foundation.IReference, error)
}

// statusError returns the error for a non-success status, with the ATT error code if there is one.
func statusError(status genericattributeprofile.GattCommunicationStatus, res protocolErrorResult) error {
	if status == genericattributeprofile.GattCommunicationStatusProtocolError {
		if code, ok := protocolError(res); ok {
			return AttributeProtocolError(code)
		}
	}
	return fmt.Errorf("operation failed with code %d", status)
}

// protocolError reads the ATT error code. The accessor panics before Windows 10 1703.
// https://learn.microsoft.com/en-us/uwp/api/windows.devices.bluetooth.genericattributeprofile.gattreadresult.protocolerror
func protocolError(res protocolErrorResult) (code uint8, ok bool) {
	defer func() {
		if recover() != nil {
			code, ok = 0, false
		}
	}()
	ref, err := res.GetProtocolError()
	if err != nil || ref == nil {
		return 0, false
	}
	defer ref.Release()
	// IReference<UInt8> writes the byte into the low byte of the value.
	v, err := ref.GetValue()
	if err != nil {
		return 0, false
	}
	return uint8(uintptr(v)), true
}
