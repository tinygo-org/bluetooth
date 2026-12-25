package bluetooth

// Service is a GATT service to be used in AddService.
type Service struct {
	id     uint64
	handle uint16
	UUID
	Characteristics []CharacteristicConfig
}

type WriteEvent = func(client Connection, offset int, value []byte)

// CharacteristicConfig contains some parameters for the configuration of a
// single characteristic.
//
// The Handle field may be nil. If it is set, it points to a characteristic
// handle that can be used to access the characteristic at a later time.
type CharacteristicConfig struct {
	Handle *Characteristic
	UUID
	Value      []byte
	Flags      CharacteristicPermissions
	WriteEvent WriteEvent

	// ReadSecurity and WriteSecurity set the security level needed to read
	// and write the characteristic value. The zero value (SecurityOpen)
	// requires no pairing. They are supported on Nordic SoftDevices and HCI
	// boards; other backends ignore them. HCI boards pair with Just Works
	// only, so a level above SecurityEncrypted always fails there. They also
	// send notifications only on a link that meets ReadSecurity.
	ReadSecurity  SecurityLevel
	WriteSecurity SecurityLevel

	// Descriptors are extra descriptors added to the characteristic, in
	// addition to the ones the stack manages itself (like the CCCD). They are
	// needed by some profiles, for example the Report Reference descriptor of
	// HID. Descriptors are currently only supported on Nordic SoftDevices;
	// other backends ignore them.
	Descriptors []DescriptorConfig
}

// DescriptorConfig describes a static, read-only GATT descriptor attached to
// a characteristic.
type DescriptorConfig struct {
	UUID
	Value []byte

	// ReadSecurity sets the security level needed to read the descriptor
	// value. The zero value (SecurityOpen) requires no pairing.
	ReadSecurity SecurityLevel
}

// SecurityLevel is the link security needed to access a characteristic value.
type SecurityLevel uint8

const (
	// SecurityOpen requires no encryption (the default).
	SecurityOpen SecurityLevel = iota
	// SecurityEncrypted requires an encrypted link, but no MITM protection
	// (Just Works pairing is enough).
	SecurityEncrypted
	// SecurityAuthenticated requires an encrypted link with MITM protection
	// (passkey or numeric comparison pairing).
	SecurityAuthenticated
	// SecurityLESCAuthenticated requires a LE Secure Connections encrypted
	// link with MITM protection.
	SecurityLESCAuthenticated
)

// CharacteristicPermissions lists a number of basic permissions/capabilities
// that clients have regarding this characteristic. For example, if you want to
// allow clients to read the value of this characteristic (a common scenario),
// set the Read permission.
type CharacteristicPermissions uint8

// Characteristic permission bitfields.
const (
	CharacteristicBroadcastPermission CharacteristicPermissions = 1 << iota
	CharacteristicReadPermission
	CharacteristicWriteWithoutResponsePermission
	CharacteristicWritePermission
	CharacteristicNotifyPermission
	CharacteristicIndicatePermission

	characteristicPermissionsMask CharacteristicPermissions = 1<<iota - 1
)

// Broadcast returns whether broadcasting of the value is permitted.
func (p CharacteristicPermissions) Broadcast() bool {
	return p&CharacteristicBroadcastPermission != 0
}

// Read returns whether reading of the value is permitted.
func (p CharacteristicPermissions) Read() bool {
	return p&CharacteristicReadPermission != 0
}

// Write returns whether writing of the value with Write Request is permitted.
func (p CharacteristicPermissions) Write() bool {
	return p&CharacteristicWritePermission != 0
}

// WriteWithoutResponse returns whether writing of the value with Write Command
// is permitted.
func (p CharacteristicPermissions) WriteWithoutResponse() bool {
	return p&CharacteristicWriteWithoutResponsePermission != 0
}

// Notify returns whether notifications are permitted.
func (p CharacteristicPermissions) Notify() bool {
	return p&CharacteristicNotifyPermission != 0
}

// Indicate returns whether indications are permitted.
func (p CharacteristicPermissions) Indicate() bool {
	return p&CharacteristicIndicatePermission != 0
}
