// SPDX-License-Identifier: BSD-3-Clause

// Package classic holds the types that the Bluetooth Classic (BR/EDR)
// packages share.
package classic

import (
	"errors"
	"strconv"
)

// Addr is a device address in wire order, least significant byte first.
type Addr [6]byte

// String formats the address as "AA:BB:CC:DD:EE:FF".
func (a Addr) String() string {
	const hex = "0123456789ABCDEF"
	b := make([]byte, 0, 17)
	for i := 5; i >= 0; i-- {
		b = append(b, hex[a[i]>>4], hex[a[i]&15])
		if i > 0 {
			b = append(b, ':')
		}
	}
	return string(b)
}

// ParseAddr parses "AA:BB:CC:DD:EE:FF".
func ParseAddr(s string) (Addr, error) {
	var a Addr
	if len(s) != 17 {
		return a, errors.New("classic: bad address " + strconv.Quote(s))
	}
	for i := 0; i < 6; i++ {
		v, err := strconv.ParseUint(s[i*3:i*3+2], 16, 8)
		if err != nil || i < 5 && s[i*3+2] != ':' {
			return a, errors.New("classic: bad address " + strconv.Quote(s))
		}
		a[5-i] = byte(v)
	}
	return a, nil
}

// Class of device values. See Bluetooth Assigned Numbers section 2.8.
const (
	ClassLoudspeaker = 0x240414
	ClassAudioSource = 0x240428
)

// Device is a device found by an inquiry.
type Device struct {
	Addr  Addr
	Class uint32
	Name  string
	RSSI  int8

	// PageScanRepetition and ClockOffset come from the inquiry and make a
	// later connection faster.
	PageScanRepetition byte
	ClockOffset        uint16
}

// Audio reports whether the device renders audio, such as a speaker or
// headphones.
func (d Device) Audio() bool { return d.Class>>8&0x1F == 0x04 }

// KeyStore keeps the link keys of paired devices.
type KeyStore interface {
	Key(Addr) ([16]byte, bool)
	SetKey(Addr, [16]byte)
	DeleteKey(Addr)
}

// MemKeys is a KeyStore in memory.
type MemKeys map[Addr][16]byte

func (m MemKeys) Key(a Addr) ([16]byte, bool) { k, ok := m[a]; return k, ok }
func (m MemKeys) SetKey(a Addr, k [16]byte)   { m[a] = k }
func (m MemKeys) DeleteKey(a Addr)            { delete(m, a) }
