//go:build !baremetal

package bluetooth

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

var (
	_ GATTCService        = (*DeviceService)(nil)
	_ GATTCCharacteristic = (*DeviceCharacteristic)(nil)
)

var errDupNotif = errors.New("unclosed notifications")

// UUIDWrapper is a type alias for UUID so we ensure no conflicts with
// struct method of the same name.
type uuidWrapper = UUID

// DeviceService is a BLE service on a connected peripheral device.
type DeviceService struct {
	uuidWrapper
	adapter     *Adapter
	servicePath string
}

// UUID returns the UUID for this DeviceService.
func (s DeviceService) UUID() UUID {
	return s.uuidWrapper
}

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
//
// On Linux with BlueZ, this just waits for the ServicesResolved signal (if
// services haven't been resolved yet) and uses this list of cached services.
func (d Device) DiscoverServices(uuids []UUID) ([]DeviceService, error) {
	start := time.Now()

	for {
		resolved, err := d.device.GetProperty("org.bluez.Device1.ServicesResolved")
		if err != nil {
			return nil, err
		}
		if resolved.Value().(bool) {
			break
		}
		// This is a terrible hack, but I couldn't find another way.
		// TODO: actually there is, by waiting for a property change event of
		// ServicesResolved.
		time.Sleep(10 * time.Millisecond)
		if time.Since(start) > 10*time.Second {
			return nil, errors.New("timeout on DiscoverServices")
		}
	}

	services := []DeviceService{}
	uuidServices := make(map[UUID]struct{})
	servicesFound := 0

	// Iterate through all objects managed by BlueZ, hoping to find the services
	// we're looking for.
	var list map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := d.adapter.bluez.Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&list)
	if err != nil {
		return nil, err
	}
	objects := make([]string, 0, len(list))
	for objectPath := range list {
		objects = append(objects, string(objectPath))
	}
	sort.Strings(objects)
	for _, objectPath := range objects {
		if !strings.HasPrefix(objectPath, string(d.device.Path())+"/service") {
			continue
		}
		properties, ok := list[dbus.ObjectPath(objectPath)]["org.bluez.GattService1"]
		if !ok {
			continue
		}

		serviceUUID, _ := ParseUUID(properties["UUID"].Value().(string))

		if len(uuids) > 0 {
			found := false
			for _, uuid := range uuids {
				if uuid == serviceUUID {
					// One of the services we're looking for.
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}

		if _, ok := uuidServices[serviceUUID]; ok {
			// There is more than one service with the same UUID?
			// Don't overwrite it, to keep the servicesFound count correct.
			continue
		}

		ds := DeviceService{
			uuidWrapper: serviceUUID,
			adapter:     d.adapter,
			servicePath: objectPath,
		}

		services = append(services, ds)
		servicesFound++
		uuidServices[serviceUUID] = struct{}{}
	}

	if servicesFound < len(uuids) {
		return nil, ErrServiceNotFound
	}

	return services, nil
}

// DeviceCharacteristic is a BLE characteristic on a connected peripheral
// device.
type DeviceCharacteristic struct {
	uuidWrapper
	adapter                      *Adapter
	permissions                  CharacteristicPermissions
	characteristic               dbus.BusObject
	property                     chan *dbus.Signal // channel where notifications are reported
	propertiesChangedMatchOption dbus.MatchOption  // the same value must be passed to RemoveMatchSignal
}

// Permissions returns the permissions of this characteristic on the remote
// device. See Bluetooth Core Specification 6.0, Vol 3, Part G, Table 3.5.
func (c DeviceCharacteristic) Permissions() CharacteristicPermissions {
	return c.permissions
}

// UUID returns the UUID for this DeviceCharacteristic.
func (c DeviceCharacteristic) UUID() UUID {
	return c.uuidWrapper
}

// DiscoverCharacteristics discovers characteristics in this service. Pass a
// list of characteristic UUIDs you are interested in to this function. Either a
// list of all requested services is returned, or if some services could not be
// discovered an error is returned. If there is no error, the characteristics
// slice has the same length as the UUID slice with characteristics in the same
// order in the slice as in the requested UUID list.
//
// Passing a nil slice of UUIDs will return a complete
// list of characteristics.
func (s DeviceService) DiscoverCharacteristics(uuids []UUID) ([]DeviceCharacteristic, error) {
	var chars []DeviceCharacteristic
	if len(uuids) > 0 {
		// The caller wants to get a list of characteristics in a specific
		// order.
		chars = make([]DeviceCharacteristic, len(uuids))
	}

	// Iterate through all objects managed by BlueZ, hoping to find the
	// characteristic we're looking for.
	var list map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := s.adapter.bluez.Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&list)
	if err != nil {
		return nil, err
	}
	objects := make([]string, 0, len(list))
	for objectPath := range list {
		objects = append(objects, string(objectPath))
	}
	sort.Strings(objects)
	for _, objectPath := range objects {
		if !strings.HasPrefix(objectPath, s.servicePath+"/char") {
			continue
		}
		properties, ok := list[dbus.ObjectPath(objectPath)]["org.bluez.GattCharacteristic1"]
		if !ok {
			continue
		}
		cuuid, _ := ParseUUID(properties["UUID"].Value().(string))
		flags, _ := properties["Flags"].Value().([]string)
		char := DeviceCharacteristic{
			uuidWrapper:    cuuid,
			adapter:        s.adapter,
			permissions:    bluezFlags(flags),
			characteristic: s.adapter.bus.Object("org.bluez", dbus.ObjectPath(objectPath)),
		}

		if len(uuids) > 0 {
			// The caller wants to get a list of characteristics in a specific
			// order. Check whether this is one of those.
			for i, uuid := range uuids {
				if chars[i] != (DeviceCharacteristic{}) {
					// To support multiple identical characteristics, we need to
					// ignore the characteristics that are already found. See:
					// https://github.com/tinygo-org/bluetooth/issues/131
					continue
				}
				if cuuid == uuid {
					// one of the characteristics we're looking for.
					chars[i] = char
					break
				}
			}
		} else {
			// The caller wants to get all characteristics, in any order.
			chars = append(chars, char)
		}
	}

	// Check that we have found all characteristics.
	for _, char := range chars {
		if char == (DeviceCharacteristic{}) {
			return nil, ErrCharacteristicNotFound
		}
	}

	return chars, nil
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

// WriteWithoutResponse replaces the characteristic value with a new value. The
// call will return before all data has been written. A limited number of such
// writes can be in flight at any given time. This call is also known as a
// "write command" (as opposed to a write request).
func (c DeviceCharacteristic) WriteWithoutResponse(p []byte) (int, error) {
	args := map[string]any{"type": "command"}
	if err := c.characteristic.Call("org.bluez.GattCharacteristic1.WriteValue", 0, p, args).Err; err != nil {
		return 0, err
	}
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

// Write replaces the characteristic value with a new value. The
// call will return after all data has been written.
func (c DeviceCharacteristic) Write(p []byte) (int, error) {
	args := map[string]any{"type": "request"}
	if err := c.characteristic.Call("org.bluez.GattCharacteristic1.WriteValue", 0, p, args).Err; err != nil {
		return 0, err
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

// EnableNotifications enables notifications in the Client Characteristic
// Configuration Descriptor (CCCD). This means that most peripherals will send a
// notification with a new value every time the value of the characteristic
// changes.
//
// Users may call EnableNotifications with a nil callback to disable notifications.
func (c *DeviceCharacteristic) EnableNotifications(callback func(buf []byte)) error {
	switch callback {
	default:
		if c.property != nil {
			return errDupNotif
		}

		// Figure out the path of the device that this characteristic belongs to
		devicePath := dbus.ObjectPath(path.Dir(path.Dir(string(c.characteristic.Path()))))

		// Start watching for changes in the Value property.
		c.property = make(chan *dbus.Signal)
		c.adapter.bus.Signal(c.property)
		c.propertiesChangedMatchOption = dbus.WithMatchInterface("org.freedesktop.DBus.Properties")
		c.adapter.bus.AddMatchSignal(c.propertiesChangedMatchOption)

		err := c.characteristic.Call("org.bluez.GattCharacteristic1.StartNotify", 0).Err
		if err != nil {
			return err
		}

		go func() {
			for sig := range c.property {
				if sig.Name == "org.freedesktop.DBus.Properties.PropertiesChanged" {
					interfaceName := sig.Body[0].(string)

					switch {
					case interfaceName == "org.bluez.Device1" && sig.Path == devicePath:
						changes := sig.Body[1].(map[string]dbus.Variant)

						if connected, ok := changes["Connected"].Value().(bool); ok && !connected {
							c.EnableNotifications(nil)
							return
						}
					case interfaceName != "org.bluez.GattCharacteristic1":
						continue
					case sig.Path != c.characteristic.Path():
						continue
					}

					changes := sig.Body[1].(map[string]dbus.Variant)
					if value, ok := changes["Value"].Value().([]byte); ok {
						callback(value)
					}
				}
			}
		}()

		return nil

	case nil:
		if c.property == nil {
			return nil
		}
		// Make the D-Bus call to stop notifications on the characteristic.
		stopNotifyErr := c.characteristic.Call("org.bluez.GattCharacteristic1.StopNotify", 0).Err
		// Still clean up other resources if there was an error
		removeSignalErr := c.adapter.bus.RemoveMatchSignal(c.propertiesChangedMatchOption)
		c.adapter.bus.RemoveSignal(c.property)
		close(c.property)
		c.property = nil

		// If there were errors, prioritize notify err
		if stopNotifyErr == nil {
			return removeSignalErr
		}
		return stopNotifyErr
	}
}

// GetMTU returns the MTU for the characteristic.
func (c DeviceCharacteristic) GetMTU() (uint16, error) {
	mtu, err := c.characteristic.GetProperty("org.bluez.GattCharacteristic1.MTU")
	if err != nil {
		return uint16(0), err
	}
	return mtu.Value().(uint16), nil
}

// Read reads the current characteristic value.
func (c DeviceCharacteristic) Read(data []byte) (int, error) {
	options := make(map[string]interface{})
	var result []byte
	err := c.characteristic.Call("org.bluez.GattCharacteristic1.ReadValue", 0, options).Store(&result)
	if err != nil {
		return 0, err
	}
	return copyValue(data, result)
}

// ReadWithContext reads the current characteristic value, abandoning the read
// if ctx is cancelled.
//
// Not yet implemented on this platform; use Read.
func (c DeviceCharacteristic) ReadWithContext(ctx context.Context, data []byte) (n int, err error) {
	return 0, errNotYetImplmented
}

// bluezCharFlags lists the BlueZ characteristic flags in permission bit order.
// See BlueZ doc/org.bluez.GattCharacteristic.rst, the Flags property.
var bluezCharFlags = [...]string{
	"broadcast",
	"read",
	"write-without-response",
	"write",
	"notify",
	"indicate",
}

// bluezFlags changes BlueZ characteristic flags to permissions. BlueZ names the
// bits of the properties byte. See BlueZ src/gatt-client.c.
func bluezFlags(flags []string) (p CharacteristicPermissions) {
	for _, f := range flags {
		for i, name := range bluezCharFlags {
			if f == name {
				p |= CharacteristicPermissions(1) << i
			}
		}
	}

	return p
}

// bluezFlagNames changes permissions to BlueZ characteristic flags.
func bluezFlagNames(p CharacteristicPermissions) (flags []string) {
	for i, name := range bluezCharFlags {
		if p&(CharacteristicPermissions(1)<<i) != 0 {
			flags = append(flags, name)
		}
	}

	return flags
}
