package bluetooth

import (
	"context"
	"errors"
	"strconv"
	"time"
)

var (
	errScanning                  = errors.New("bluetooth: a scan is already in progress")
	errNotScanning               = errors.New("bluetooth: there is no scan in progress")
	errScanStopped               = errors.New("bluetooth: scan was stopped unexpectedly")
	errAdvertisementPacketTooBig = errors.New("bluetooth: advertisement packet overflows")
	errScanResponseTooBig        = errors.New("bluetooth: scan response packet overflows")
	errNotYetImplmented          = errors.New("bluetooth: not implemented")
	errNotSupported              = errors.New("bluetooth: not supported")
	errInvalidTxPower            = errors.New("bluetooth: invalid transmit power level")
)

const (
	// Public address
	GAPAddressTypePublic = 0x00
	// Random Static address
	GAPAddressTypeRandomStatic = 0x01
	// Private Resolvable address
	GAPAddressTypeRandomPrivateResolvable = 0x02
	// Private Non-Resolvable address
	GAPAddressTypeRandomPrivateNonResolvable = 0x03
)

type AdvertisingType int

const (
	// AdvertisingTypeInd - connectable undirected.
	AdvertisingTypeInd AdvertisingType = iota

	// AdvertisingTypeDirectInd - connectable directed.
	AdvertisingTypeDirectInd

	// AdvertisingTypeScanInd - scannable undirected.
	AdvertisingTypeScanInd

	// AdvertisingTypeNonConnInd - non-connectable undirected.
	AdvertisingTypeNonConnInd
)

// AdvertisementOptions configures an advertisement instance. More options may
// be added over time.
type AdvertisementOptions struct {
	AdvertisementType AdvertisingType

	// The (complete) local name that will be advertised. Optional, omitted if
	// this is a zero-length string.
	LocalName string

	// ServiceUUIDs are the services (16-bit or 128-bit) that are broadcast as
	// part of the advertisement packet, in data types such as "complete list of
	// 128-bit UUIDs".
	ServiceUUIDs []UUID

	// Interval in BLE-specific units. Create an interval by using NewDuration.
	Interval Duration

	// ManufacturerData stores Advertising Data.
	ManufacturerData []ManufacturerDataElement

	// ServiceData stores Advertising Data.
	ServiceData []ServiceDataElement

	// Appearance is the Appearance value (defined in the Bluetooth assigned
	// numbers, for example 961 for a keyboard) added to the advertisement.
	// On Nordic SoftDevices it is also set as the GAP Appearance
	// characteristic, which hosts use to recognize device types such as HID
	// keyboards. The zero value omits it.
	Appearance uint16

	// ScanResponse is sent in reply to an active scan. Platforms that do not
	// support it ignore it.
	ScanResponse AdvertisementFields

	// KeepAdvertising starts the advertisement again after a central
	// connects, while there is room for more connections. Platforms that do
	// not support it ignore it.
	KeepAdvertising bool
}

// Manufacturer data that's part of an advertisement packet.
type ManufacturerDataElement struct {
	// The company ID, which must be one of the assigned company IDs.
	// The full list is in here:
	// https://www.bluetooth.com/specifications/assigned-numbers/
	// The list can also be viewed here:
	// https://bitbucket.org/bluetooth-SIG/public/src/main/assigned_numbers/company_identifiers/company_identifiers.yaml
	// The value 0xffff can also be used for testing.
	CompanyID uint16

	// The value, which can be any value but can't be very large.
	Data []byte
}

// ServiceDataElement strores a uuid/byte-array pair used as ServiceData advertisment elements
type ServiceDataElement struct {
	// Service UUID.
	// The list can also be viewed here:
	// https://bitbucket.org/bluetooth-SIG/public/src/main/assigned_numbers/uuids/service_uuids.yaml
	UUID UUID
	// the data byte array
	Data []byte
}

// Duration is the unit of time used in BLE, in 0.625µs units. This unit of time
// is used throughout the BLE stack.
type Duration uint16

// NewDuration returns a new Duration, in units of 0.625µs. It is used both for
// advertisement intervals and for connection parameters.
func NewDuration(interval time.Duration) Duration {
	// Convert an interval to units of 0.625µs.
	return Duration(uint64(interval / (625 * time.Microsecond)))
}

// Duration returns the duration as a time.Duration.
func (d Duration) Duration() time.Duration {
	return time.Duration(d) * 625 * time.Microsecond
}

// Connection is a numeric identifier that indicates a connection handle.
type Connection uint16

// GAPDevice is the shared interface that all platform-specific Device types must implement.
type GAPDevice interface {
	// DiscoverServices returns ErrServiceNotFound if a requested service is not on the device.
	DiscoverServices(uuids []UUID) ([]DeviceService, error)
	DiscoverServicesWithContext(ctx context.Context, uuids []UUID) ([]DeviceService, error)
	RequestConnectionParams(params ConnectionParams) error
	Connected() (bool, error)
	Disconnect() error
}

// Role is the role of the local device in a connection.
type Role uint8

const (
	// RoleUnknown means that the platform does not report the role.
	RoleUnknown Role = iota
	// RoleCentral means that this device made the connection.
	RoleCentral
	// RolePeripheral means that the other device made the connection.
	RolePeripheral
)

// ScanResult contains information from when an advertisement packet was
// received. It is passed as a parameter to the callback of the Scan method.
type ScanResult struct {
	// Bluetooth address of the scanned device.
	Address Address

	// Signal strength of the  advertisement packet.
	RSSI int16

	// Directed reports a directed advertisement.
	Directed bool

	// The data obtained from the advertisement data, which may contain many
	// different properties.
	// Warning: this data may only stay valid until the next event arrives. If
	// you need any of the fields to stay alive until after the callback
	// returns, copy them.
	AdvertisementPayload
}

// AdvertisementPayload contains information obtained during a scan (see
// ScanResult). It is provided as an interface as there are two possible
// implementations: an implementation that works with raw data (usually on
// low-level BLE stacks) and an implementation that works with structured data.
type AdvertisementPayload interface {
	// LocalName is the (complete or shortened) local name of the device.
	// Please note that many devices do not broadcast a local name, but may
	// broadcast other data (e.g. manufacturer data or service UUIDs) with which
	// they may be identified.
	LocalName() string

	// HasServiceUUID returns true whether the given UUID is present in the
	// advertisement payload as a Service Class UUID. It checks both 16-bit
	// UUIDs and 128-bit UUIDs.
	HasServiceUUID(UUID) bool

	// ServiceUUIDs returns all of the Service Class UUIDs present in the
	// advertisement payload.  Where possible, using HasServiceUUID() is preferred
	// because this may need to construct the UUIDs on the fly.  The caller may
	// not modify the returned UUIDs.
	ServiceUUIDs() []UUID

	// Bytes returns the raw advertisement packet, if available. It returns nil
	// if this data is not available.
	Bytes() []byte

	// ManufacturerData returns a slice with all the manufacturer data present in the
	// advertising. It may be empty.
	ManufacturerData() []ManufacturerDataElement

	// ServiceData returns a slice with all the service data present in the
	// advertising. It may be empty.
	ServiceData() []ServiceDataElement
}

// AdvertisementFields contains advertisement fields in structured form.
type AdvertisementFields struct {
	// The LocalName part of the advertisement (either the complete local name
	// or the shortened local name).
	LocalName string

	// ServiceUUIDs are the services (16-bit or 128-bit) that are broadcast as
	// part of the advertisement packet, in data types such as "complete list of
	// 128-bit UUIDs".
	ServiceUUIDs []UUID

	// ManufacturerData is the manufacturer data of the advertisement.
	ManufacturerData []ManufacturerDataElement

	// ServiceData is the service data of the advertisement.
	ServiceData []ServiceDataElement
}

// advertisementFields wraps AdvertisementFields to implement the
// AdvertisementPayload interface. The methods to implement the interface (such
// as LocalName) cannot be implemented on AdvertisementFields because they would
// conflict with field names.
type advertisementFields struct {
	AdvertisementFields
}

// LocalName returns the underlying LocalName field.
func (p *advertisementFields) LocalName() string {
	return p.AdvertisementFields.LocalName
}

// HasServiceUUID returns true whether the given UUID is present in the
// advertisement payload as a Service Class UUID.
func (p *advertisementFields) HasServiceUUID(uuid UUID) bool {
	for _, u := range p.AdvertisementFields.ServiceUUIDs {
		if u == uuid {
			return true
		}
	}
	return false
}

// ServiceUUIDs returns the set of Service Class UUIDs present in the
// advertisement payload.  The caller may not modify the returned UUIDs.
func (p *advertisementFields) ServiceUUIDs() []UUID {
	return p.AdvertisementFields.ServiceUUIDs
}

// Bytes returns nil, as structured advertisement data does not have the
// original raw advertisement data available.
func (p *advertisementFields) Bytes() []byte {
	return nil
}

// ManufacturerData returns the underlying ManufacturerData field.
func (p *advertisementFields) ManufacturerData() []ManufacturerDataElement {
	return p.AdvertisementFields.ManufacturerData
}

// ServiceData returns the underlying ServiceData field.
func (p *advertisementFields) ServiceData() []ServiceDataElement {
	return p.AdvertisementFields.ServiceData
}

// rawAdvertisementPayload encapsulates a raw advertisement packet. Methods to
// get the data (such as LocalName()) will parse just the needed field. Scanning
// the data should be fast as most advertisement packets only have a very small
// (3 or so) amount of fields.
type rawAdvertisementPayload struct {
	data [31]byte
	len  uint8
}

// Bytes returns the raw advertisement packet as a byte slice.
func (buf *rawAdvertisementPayload) Bytes() []byte {
	return buf.data[:buf.len]
}

// nextADField splits the first AD field off the front of an advertisement
// payload. It returns the field type, the field data (excluding the length and
// type bytes) and the remainder of the payload. It returns ok=false once there
// are no more usable fields, which includes malformed input: advertisement data
// comes straight off the air, so a field length that runs past the end of the
// buffer must not be trusted.
//
// See this list of field types:
// https://www.bluetooth.com/specifications/assigned-numbers/generic-access-profile/
func nextADField(data []byte) (fieldType byte, field, rest []byte, ok bool) {
	if len(data) < 2 {
		return 0, nil, nil, false
	}
	fieldLength := int(data[0])
	if fieldLength < 1 || fieldLength+1 > len(data) {
		// A zero length marks the end of the significant part of the payload,
		// and a length beyond the end of the buffer means it is malformed.
		// Either way, stop here.
		return 0, nil, nil, false
	}
	return data[1], data[2 : fieldLength+1], data[fieldLength+1:], true
}

// findField returns the data of a specific field in the advertisement packet.
func (buf *rawAdvertisementPayload) findField(fieldType byte) []byte {
	data := buf.Bytes()
	for {
		typ, field, rest, ok := nextADField(data)
		if !ok {
			return nil
		}
		if typ == fieldType {
			return field
		}
		data = rest
	}
}

// LocalName returns the local name (complete or shortened) in the advertisement
// payload.
func (buf *rawAdvertisementPayload) LocalName() string {
	b := buf.findField(9) // Complete Local Name
	if len(b) != 0 {
		return string(b)
	}
	b = buf.findField(8) // Shortened Local Name
	if len(b) != 0 {
		return string(b)
	}
	return ""
}

// HasServiceUUID returns true whether the given UUID is present in the
// advertisement payload as a Service Class UUID. It checks both 16-bit UUIDs
// and 128-bit UUIDs.
func (buf *rawAdvertisementPayload) HasServiceUUID(uuid UUID) bool {
	if uuid.Is16Bit() {
		b := buf.findField(0x03) // Complete List of 16-bit Service Class UUIDs
		if len(b) == 0 {
			b = buf.findField(0x02) // Incomplete List of 16-bit Service Class UUIDs
		}
		uuid := uuid.Get16Bit()
		for i := 0; i < len(b)/2; i++ {
			foundUUID := uint16(b[i*2]) | (uint16(b[i*2+1]) << 8)
			if uuid == foundUUID {
				return true
			}
		}
		return false
	} else {
		b := buf.findField(0x07) // Complete List of 128-bit Service Class UUIDs
		if len(b) == 0 {
			b = buf.findField(0x06) // Incomplete List of 128-bit Service Class UUIDs
		}
		uuidBuf1 := uuid.BytesLittleEndian()
		for i := 0; i < len(b)/16; i++ {
			uuidBuf2 := b[i*16 : i*16+16]
			match := true
			for i, c := range uuidBuf1 {
				if c != uuidBuf2[i] {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
		return false
	}
}

// ServiceUUIDs returns the set of Service Class UUIDs in the advertisement
// payload.  Both 16-bit UUIDs and 128-bit UUIDs will be included.
func (buf *rawAdvertisementPayload) ServiceUUIDs() []UUID {
	var uuids []UUID
	b := buf.findField(0x03) // Complete List of 16-bit Service Class UUIDs
	if len(b) == 0 {
		b = buf.findField(0x02) // Incomplete List of 16-bit Service Class UUIDs
	}
	for i := 0; i < len(b)/2; i++ {
		uuids = append(uuids, New16BitUUID(uint16(b[i*2])|(uint16(b[i*2+1])<<8)))
	}
	b = buf.findField(0x07) // Complete List of 128-bit Service Class UUIDs
	if len(b) == 0 {
		b = buf.findField(0x06) // Incomplete List of 128-bit Service Class UUIDs
	}
	for i := 0; i < len(b)/16; i++ {
		var uuid UUID
		_ = uuid.UnmarshalBinary(b[i*16 : i*16+16])
		uuids = append(uuids, uuid)
	}
	return uuids
}

// ManufacturerData returns the manufacturer data in the advertisement payload.
func (buf *rawAdvertisementPayload) ManufacturerData() []ManufacturerDataElement {
	var manufacturerData []ManufacturerDataElement
	data := buf.Bytes()
	for {
		fieldType, field, rest, ok := nextADField(data)
		if !ok {
			break
		}
		data = rest

		if fieldType != 0xff {
			continue
		}
		if len(field) < 2 { // no room for the company ID
			continue
		}
		key := uint16(field[0]) | uint16(field[1])<<8
		manufacturerData = append(manufacturerData, ManufacturerDataElement{
			CompanyID: key,
			Data:      field[2:],
		})
	}
	return manufacturerData
}

// ServiceData returns the service data in the advertisment payload
func (buf *rawAdvertisementPayload) ServiceData() []ServiceDataElement {
	var serviceData []ServiceDataElement
	data := buf.Bytes()
	for {
		fieldType, field, rest, ok := nextADField(data)
		if !ok {
			break
		}
		data = rest

		switch fieldType {
		case 0x16: // 16-bit uuid
			if len(field) < 2 {
				continue
			}
			serviceData = append(serviceData, ServiceDataElement{
				UUID: New16BitUUID(uint16(field[0]) + (uint16(field[1]) << 8)),
				Data: field[2:],
			})
		case 0x20: // 32-bit uuid
			if len(field) < 4 {
				continue
			}
			serviceData = append(serviceData, ServiceDataElement{
				UUID: New32BitUUID(uint32(field[0]) + (uint32(field[1]) << 8) + (uint32(field[2]) << 16) + (uint32(field[3]) << 24)),
				Data: field[4:],
			})
		case 0x21: // 128-bit uuid
			if len(field) < 16 {
				continue
			}
			var uuidArray [16]byte
			copy(uuidArray[:], field[:16])
			serviceData = append(serviceData, ServiceDataElement{
				UUID: UUIDFromBytes(uuidArray),
				Data: field[16:],
			})
		}
	}
	return serviceData
}

// reset restores this buffer to the original state.
func (buf *rawAdvertisementPayload) reset() {
	// The data is not reset (only the length), because with a zero length the
	// data is undefined.
	buf.len = 0
}

// addFromOptions constructs a new advertisement payload (assumed to be empty
// before the call) from the advertisement options. It returns true if it fits,
// false otherwise.
func (buf *rawAdvertisementPayload) addFromOptions(options AdvertisementOptions) (ok bool) {
	// do not add flags for non-connectable advertisements
	if options.AdvertisementType != AdvertisingTypeNonConnInd {
		buf.addFlags(0x06)
	}
	if options.LocalName != "" {
		if !buf.addCompleteLocalName(options.LocalName) {
			return false
		}
	}
	if options.Appearance != 0 {
		if !buf.addAppearance(options.Appearance) {
			return false
		}
	}
	return buf.addFields(AdvertisementFields{
		ServiceUUIDs:     options.ServiceUUIDs,
		ManufacturerData: options.ManufacturerData,
		ServiceData:      options.ServiceData,
	})
}

// addFields adds the advertisement fields to the payload. It returns true if
// they fit, false otherwise.
func (buf *rawAdvertisementPayload) addFields(fields AdvertisementFields) (ok bool) {
	if fields.LocalName != "" {
		if !buf.addCompleteLocalName(fields.LocalName) {
			return false
		}
	}
	// TODO: if there are multiple 16-bit UUIDs, they should be listed in
	// one field.
	// This is not possible for 128-bit service UUIDs (at least not in
	// legacy advertising) because of the 31-byte advertisement packet
	// limit.
	for _, uuid := range fields.ServiceUUIDs {
		if !buf.addServiceUUID(uuid) {
			return false
		}
	}

	for _, element := range fields.ManufacturerData {
		if !buf.addManufacturerData(element.CompanyID, element.Data) {
			return false
		}
	}

	for _, element := range fields.ServiceData {
		if !buf.addServiceData(element.UUID, element.Data) {
			return false
		}
	}

	return true
}

// isEmpty reports whether no field is set.
func (fields *AdvertisementFields) isEmpty() bool {
	return fields.LocalName == "" && len(fields.ServiceUUIDs) == 0 &&
		len(fields.ManufacturerData) == 0 && len(fields.ServiceData) == 0
}

// buildHCIPayloads builds the advertising data and the scan response data for
// an HCI controller. Without a ScanResponse the local name goes into the scan
// response, as it always has on HCI.
func buildHCIPayloads(options AdvertisementOptions, adv, rsp *rawAdvertisementPayload) error {
	adv.reset()
	rsp.reset()
	scanResponse := options.ScanResponse
	if scanResponse.isEmpty() {
		scanResponse.LocalName = options.LocalName
		options.LocalName = ""
	}
	if !adv.addFromOptions(options) {
		return errAdvertisementPacketTooBig
	}
	if !rsp.addFields(scanResponse) {
		return errScanResponseTooBig
	}
	return nil
}

// resumeAdvertising reports whether an HCI adapter must enable a started
// advertisement again after a device connected or disconnected. The controller
// stops advertising when a central connects to it. See Core v5.4 Vol 4 Part E
// section 7.8.9.
func resumeAdvertising(keep, room, connected bool, role Role) bool {
	if keep {
		return room
	}

	return !connected && role != RoleCentral
}

// addAppearance adds an Appearance field to the advertisement buffer. It
// returns true on success (the appearance can be added) and false on failure.
func (buf *rawAdvertisementPayload) addAppearance(appearance uint16) (ok bool) {
	if int(buf.len)+4 > len(buf.data) {
		return false // appearance doesn't fit
	}

	buf.data[buf.len+0] = 3                     // length of field (including type)
	buf.data[buf.len+1] = 0x19                  // type, 0x19 means Appearance
	buf.data[buf.len+2] = byte(appearance)      // low byte
	buf.data[buf.len+3] = byte(appearance >> 8) // high byte
	buf.len += 4
	return true
}

// addManufacturerData adds manufacturer data ([]byte) entries to the advertisement payload.
func (buf *rawAdvertisementPayload) addManufacturerData(key uint16, value []byte) (ok bool) {
	// Check whether the field can fit this manufacturer data.
	fieldLength := len(value) + 4
	if int(buf.len)+fieldLength > len(buf.data) {
		return false
	}

	// Add the data.
	buf.data[buf.len+0] = uint8(fieldLength - 1)
	buf.data[buf.len+1] = 0xff
	buf.data[buf.len+2] = uint8(key)
	buf.data[buf.len+3] = uint8(key >> 8)
	copy(buf.data[buf.len+4:], value)
	buf.len += uint8(fieldLength)

	return true
}

// addServiceData adds service data ([]byte) entries to the advertisement payload.
func (buf *rawAdvertisementPayload) addServiceData(uuid UUID, data []byte) (ok bool) {
	switch {
	case uuid.Is16Bit():
		// check if it fits
		fieldLength := 1 + 1 + 2 + len(data) // 1 byte length, 1 byte ad type, 2 bytes uuid, actual service data
		if int(buf.len)+fieldLength > len(buf.data) {
			return false
		}
		// Add the data.
		buf.data[buf.len+0] = byte(fieldLength - 1)
		buf.data[buf.len+1] = 0x16
		buf.data[buf.len+2] = byte(uuid.Get16Bit())
		buf.data[buf.len+3] = byte(uuid.Get16Bit() >> 8)
		copy(buf.data[buf.len+4:], data)
		buf.len += uint8(fieldLength)

	case uuid.Is32Bit():
		// check if it fits
		fieldLength := 1 + 1 + 4 + len(data) // 1 byte length, 1 byte ad type, 4 bytes uuid, actual service data
		if int(buf.len)+fieldLength > len(buf.data) {
			return false
		}
		// Add the data.
		buf.data[buf.len+0] = byte(fieldLength - 1)
		buf.data[buf.len+1] = 0x20
		buf.data[buf.len+2] = byte(uuid.Get32Bit())
		buf.data[buf.len+3] = byte(uuid.Get32Bit() >> 8)
		buf.data[buf.len+4] = byte(uuid.Get32Bit() >> 16)
		buf.data[buf.len+5] = byte(uuid.Get32Bit() >> 24)
		copy(buf.data[buf.len+6:], data)
		buf.len += uint8(fieldLength)

	default: // must be 128-bit uuid
		// check if it fits
		fieldLength := 1 + 1 + 16 + len(data) // 1 byte length, 1 byte ad type, 16 bytes uuid, actual service data
		if int(buf.len)+fieldLength > len(buf.data) {
			return false
		}
		// Add the data.
		buf.data[buf.len+0] = byte(fieldLength - 1)
		buf.data[buf.len+1] = 0x21
		uuid_bytes := uuid.BytesLittleEndian()
		copy(buf.data[buf.len+2:], uuid_bytes[:])
		copy(buf.data[buf.len+2+16:], data)
		buf.len += uint8(fieldLength)

	}
	return true
}

// addFlags adds a flags field to the advertisement buffer. It returns true on
// success (the flags can be added) and false on failure.
func (buf *rawAdvertisementPayload) addFlags(flags byte) (ok bool) {
	if int(buf.len)+3 > len(buf.data) {
		return false // flags don't fit
	}

	buf.data[buf.len] = 2       // length of field (including type)
	buf.data[buf.len+1] = 0x01  // type, 0x01 means Flags
	buf.data[buf.len+2] = flags // the flags
	buf.len += 3
	return true
}

// addCompleteLocalName adds the Complete Local Name field to the advertisement
// buffer. It returns true on success (the name fits) and false on failure.
func (buf *rawAdvertisementPayload) addCompleteLocalName(name string) (ok bool) {
	if int(buf.len)+len(name)+2 > len(buf.data) {
		return false // name doesn't fit
	}

	buf.data[buf.len] = byte(len(name) + 1) // length of field (including type)
	buf.data[buf.len+1] = 9                 // type, 0x09 means Complete Local name
	copy(buf.data[buf.len+2:], name)        // copy the name into the buffer
	buf.len += byte(len(name) + 2)
	return true
}

// addServiceUUID adds a Service Class UUID (16-bit or 128-bit). It has
// currently only been designed for adding single UUIDs: multiple UUIDs are
// stored in separate fields without joining them together in one field.
func (buf *rawAdvertisementPayload) addServiceUUID(uuid UUID) (ok bool) {
	// Don't bother with 32-bit UUID support, it doesn't seem to be used in
	// practice.
	if uuid.Is16Bit() {
		if int(buf.len)+4 > len(buf.data) {
			return false // UUID doesn't fit.
		}
		shortUUID := uuid.Get16Bit()
		buf.data[buf.len+0] = 3    // length of field, including type
		buf.data[buf.len+1] = 0x03 // type, 0x03 means "Complete List of 16-bit Service Class UUIDs"
		buf.data[buf.len+2] = byte(shortUUID)
		buf.data[buf.len+3] = byte(shortUUID >> 8)
		buf.len += 4
		return true
	} else {
		if int(buf.len)+18 > len(buf.data) {
			return false // UUID doesn't fit.
		}
		buf.data[buf.len+0] = 17   // length of field, including type
		buf.data[buf.len+1] = 0x07 // type, 0x07 means "Complete List of 128-bit Service Class UUIDs"
		rawUUID := uuid.BytesLittleEndian()
		copy(buf.data[buf.len+2:], rawUUID[:])
		buf.len += 18
		return true
	}
}

// ConnectionPriority asks the platform to optimize a connection for speed or for power.
// Platforms that cannot change the connection parameters ignore it.
type ConnectionPriority uint8

const (
	// ConnectionPriorityUnspecified does not change the connection parameters.
	ConnectionPriorityUnspecified ConnectionPriority = iota

	// ConnectionPriorityThroughput gives fast data transfer and high power use.
	ConnectionPriorityThroughput

	// ConnectionPriorityBalanced gives a balance of speed and power use.
	ConnectionPriorityBalanced

	// ConnectionPriorityPowerSaving gives low power use and slow data transfer.
	ConnectionPriorityPowerSaving
)

// String returns the name of the priority.
func (p ConnectionPriority) String() string {
	switch p {
	case ConnectionPriorityThroughput:
		return "throughput"
	case ConnectionPriorityBalanced:
		return "balanced"
	case ConnectionPriorityPowerSaving:
		return "power-saving"
	case ConnectionPriorityUnspecified:
		return "unspecified"
	default:
		return "ConnectionPriority(" + strconv.Itoa(int(p)) + ")"
	}
}

// ConnectionParams are used when connecting to a peripherals or when changing
// the parameters of an active connection.
type ConnectionParams struct {
	// The timeout for the connection attempt. Not used during the rest of the
	// connection. If no duration is specified, a default timeout will be used.
	ConnectionTimeout Duration

	// Minimum and maximum connection interval. The shorter the interval, the
	// faster data can travel between both devices but also the more power they
	// will draw. If no intervals are specified, a default connection interval
	// will be used.
	MinInterval Duration
	MaxInterval Duration

	// Connection Supervision Timeout. After this time has passed with no
	// communication, the connection is considered lost. If no timeout is
	// specified, the timeout will be unchanged.
	Timeout Duration

	// Priority is an alternative to MinInterval, MaxInterval and Timeout. A platform
	// that accepts those fields uses the ones that are set instead of Priority.
	Priority ConnectionPriority
}

func (params ConnectionParams) withDefaults() ConnectionParams {
	if params.ConnectionTimeout == 0 {
		params.ConnectionTimeout = NewDuration(4 * time.Second)
	}

	// Defaults follow Apple's BLE connection guidance at
	// https://developer.apple.com/library/archive/qa/qa1931/.
	if params.MinInterval == 0 {
		params.MinInterval = NewDuration(15 * time.Millisecond)
	}
	if params.MaxInterval == 0 {
		params.MaxInterval = NewDuration(150 * time.Millisecond)
	}
	if params.Timeout == 0 {
		params.Timeout = NewDuration(2 * time.Second)
	}
	return params
}

type PHY int

const (
	// PHY1M is the 1M PHY, which is the default for Bluetooth LE.
	PHY1M PHY = iota
	// PHY2M is the 2M PHY, which allows for higher data rates but consumes more power.
	PHY2M
	// PHYCoded is the Coded PHY, which allows for longer range at the cost of lower data rates.
	PHYCoded
)
