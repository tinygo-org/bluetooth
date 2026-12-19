// SPDX-License-Identifier: BSD-3-Clause

// Package hcihost drives the BR/EDR side of a controller through package hci.
// It finds and connects devices and carries their L2CAP data. LE goes on
// through package hci on the same controller.
package hcihost

import (
	"encoding/binary"
	"errors"
	"strconv"
	"sync"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/hci"
)

// Host drives the BR/EDR side of a controller. Make one with New, then call
// Init.
type Host struct {
	hci  *hci.HCI
	keys classic.KeyStore

	// Name, Class and Discoverable are set on the controller by Init.
	Name         string
	Class        uint32
	Discoverable bool
	// Services are the 16-bit service UUIDs listed in the inquiry response.
	Services []uint16

	// KeepCentral keeps the central role on links Connect opens.
	KeepCentral bool

	// LinkPolicy is the default link policy (bit 0 role switch, bit 2 sniff).
	// Zero allows neither.
	LinkPolicy uint16
	// CentralIncoming asks for the central role on incoming links.
	CentralIncoming CentralMode

	// OnRoleChange and OnModeChange report Role Change and Mode Change events.
	// They run in the poll loop and must not block.
	OnRoleChange func(a classic.Addr, status byte, central bool)
	OnModeChange func(handle uint16, status, mode byte, interval uint16)
	// OnLinkEvent sees link and pairing events with their parameters, for a
	// log. The parameters of a new link key hold the key. Must not block.
	OnLinkEvent func(code byte, p []byte)

	// OnConnect is called for every new link before any data is passed on.
	OnConnect func(*Conn)

	// PINs are tried in turn for legacy pairing. The default is "0000".
	PINs []string

	// Pairable decides whether a device without a key may pair. Nil allows
	// all. Must not block.
	Pairable func(classic.Addr) bool

	// PairAnew ignores the kept key of a device so that it pairs again, for a
	// device that may have dropped ours.
	PairAnew func(classic.Addr) bool

	// Replace drops every other link before accepting this device.
	Replace func(classic.Addr) bool

	// Admit rejects devices it returns false for. Nil admits all. Must not
	// block.
	Admit func(classic.Addr) bool
	// OnTurnedAway is told each device Admit refused. Must not block.
	OnTurnedAway func(classic.Addr)

	keysMu sync.Mutex // the key store need not be safe for concurrent use

	cmdMu sync.Mutex
	resp  [255]byte

	mu      sync.Mutex
	waiters []*waiter
	spare   []*waiter // waiters for one event, for use again
	conns   map[uint16]*Conn
	classes map[classic.Addr]uint32 // devices asking to connect, for their Conn
	pinTry  map[classic.Addr]int    // the PIN each device gets next
	// anew is being paired again. Its key is withheld but kept until replaced.
	anew    classic.Addr
	anewSet bool
	addr    classic.Addr
}

// CentralMode is how Host.CentralIncoming asks for the central role.
type CentralMode byte

const (
	CentralNo       CentralMode = iota // stay peripheral
	CentralAtAccept                    // accept asking for the central role
	CentralSwitch                      // accept, then ask for a role switch
)

// Conn is an ACL link to another device.
type Conn struct {
	Handle uint16
	Addr   classic.Addr
	// Class is the class of device it connected with, 0 if we connected.
	Class uint32

	// Data receives each whole incoming L2CAP packet, valid only during the
	// call.
	Data func(pdu []byte)
	// MaxRx, when set, is the largest incoming L2CAP packet, header included.
	// A bigger one is dropped as it arrives, not reassembled.
	MaxRx int

	h      *Host
	rx     []byte
	rxWant int
	closed chan struct{}
	reason byte
}

// Closed is closed when the link is gone.
func (c *Conn) Closed() <-chan struct{} { return c.closed }

// Reason is why the link ended.
func (c *Conn) Reason() error { return Status(c.reason) }

// Status is a controller error code. See Core v5.4 Vol 1 Part F section 1.3.
type Status byte

func (s Status) Error() string {
	switch s {
	case 0x02:
		return "hcihost: unknown connection"
	case 0x04:
		return "hcihost: page timeout (the device did not answer)"
	case 0x05:
		return "hcihost: authentication failure"
	case 0x06:
		return "hcihost: PIN or key missing"
	case 0x08:
		return "hcihost: connection timeout"
	case 0x0B:
		return "hcihost: connection already exists"
	case 0x0C:
		return "hcihost: command disallowed"
	case 0x0F:
		return "hcihost: connection rejected"
	case 0x13:
		return "hcihost: the device ended the connection"
	case 0x16:
		return "hcihost: connection ended by us"
	}
	return "hcihost: controller error 0x" + strconv.FormatUint(uint64(s), 16)
}

// New makes a host on h. It takes the event handler and the classic ACL
// handler of h. Something must call h.Poll, such as the adapter event loop.
func New(h *hci.HCI, keys classic.KeyStore) *Host {
	x := &Host{
		hci:     h,
		keys:    keys,
		Name:    "Go Bluetooth",
		Class:   classic.ClassAudioSource,
		conns:   map[uint16]*Conn{},
		classes: map[classic.Addr]uint32{},
		pinTry:  map[classic.Addr]int{},
	}
	if h != nil {
		h.SetEventHandler(x.handleEvent)
		h.SetClassicACLHandler(x.acl)
	}
	return x
}

// ErrNoController is the error when the host has no controller, for example
// because the adapter did not enable.
var ErrNoController = errors.New("hcihost: no controller")

// Addr is the controller address, after Init.
func (h *Host) Addr() classic.Addr { return h.addr }

// Command sends a command and waits until the controller takes it. It returns
// the return parameters after the status.
func (h *Host) Command(op uint16, params []byte) ([]byte, error) {
	if h.hci == nil {
		return nil, ErrNoController
	}
	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()
	status, n, err := h.hci.Command(op, params, h.resp[:])
	if err != nil {
		return nil, err
	}
	var ret []byte
	if n > 0 {
		ret = append(ret, h.resp[:n]...)
	}
	if status != 0 {
		return ret, Status(status)
	}
	return ret, nil
}

// reply sends a command from the poll loop, which must not wait for it.
func (h *Host) reply(op uint16, params []byte) {
	_ = h.hci.SendWithoutResponse(op, params)
}

// Init sets up the BR/EDR side of the controller. Reset the controller and
// set its event mask first. The adapter does both when it is enabled.
func (h *Host) Init() error {
	if h.hci == nil {
		return ErrNoController
	}
	if err := h.hci.ReadBdAddr(); err != nil {
		return err
	}
	h.addr = classic.Addr(h.hci.Address().MAC)
	if err := h.hci.ReadBufferSize(); err != nil {
		return err
	}
	if err := h.hci.HostBufferSize(hostACLPackets); err != nil {
		return err
	}

	name := make([]byte, 248)
	copy(name, h.Name)
	cod := []byte{byte(h.Class), byte(h.Class >> 8), byte(h.Class >> 16)}
	scan := byte(0x02) // page scan: others can connect to us
	if h.Discoverable {
		scan = 0x03 // and find us
	}
	for _, c := range []struct {
		op uint16
		p  []byte
	}{
		{opWriteSimplePairingMode, []byte{1}},
		{opWriteInquiryMode, []byte{2}}, // results with RSSI and names
		{opWriteClassOfDevice, cod},
		{opWriteLocalName, name},
		{opWriteExtendedInquiry, eir(h.Name, h.Services)},
		// No sniff or role switch by default. It is steadier next to Wi-Fi.
		{opWriteDefaultLinkPolicy, []byte{byte(h.LinkPolicy), byte(h.LinkPolicy >> 8)}},
		{opWritePageTimeout, []byte{0x00, 0x20}}, // 5.12 s
		{opWriteScanEnable, []byte{scan}},
	} {
		if _, err := h.Command(c.op, c.p); err != nil {
			return err
		}
	}
	return nil
}

// hostACLPackets is the number of host ACL buffers given to Host Buffer Size.
// Host flow control is off, so the controller does not count them.
const hostACLPackets = 8

func (h *Host) admit(a classic.Addr) bool {
	return h.Admit == nil || h.Admit(a)
}

func (h *Host) nextPIN(a classic.Addr) string {
	pins := h.PINs
	if len(pins) == 0 {
		pins = []string{"0000"}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	i := h.pinTry[a] % len(pins)
	h.pinTry[a] = i + 1
	pin := pins[i]
	if len(pin) > 16 {
		pin = pin[:16]
	}
	return pin
}

func (h *Host) pairable(a classic.Addr) bool {
	if !h.admit(a) {
		return false // turned away, so no pairing either
	}
	return h.Pairable == nil || h.Pairable(a)
}

// Paired reports whether a key is kept for a.
func (h *Host) Paired(a classic.Addr) bool {
	_, ok := h.key(a)
	return ok
}

// Forget deletes the key kept for a, so that it pairs again.
func (h *Host) Forget(a classic.Addr) {
	h.keysMu.Lock()
	defer h.keysMu.Unlock()
	h.keys.DeleteKey(a)
}

func (h *Host) key(a classic.Addr) ([16]byte, bool) {
	h.keysMu.Lock()
	defer h.keysMu.Unlock()
	return h.keys.Key(a)
}

func (h *Host) setKey(a classic.Addr, k [16]byte) {
	h.keysMu.Lock()
	defer h.keysMu.Unlock()
	h.keys.SetKey(a, k)
}

// DropOthers closes every link but the one to a, waiting for each.
func (h *Host) DropOthers(a classic.Addr) {
	h.mu.Lock()
	var drop []*Conn
	for _, c := range h.conns {
		if c.Addr != a {
			drop = append(drop, c)
		}
	}
	h.mu.Unlock()
	for _, c := range drop {
		_ = c.Close()
	}
}

// Connected reports whether a link to a is up.
func (h *Host) Connected(a classic.Addr) bool {
	return h.Conn(a) != nil
}

// Conn is the link to a, or nil.
func (h *Host) Conn(a classic.Addr) *Conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.conns {
		if c.Addr == a {
			return c
		}
	}
	return nil
}

// SetAFHChannels marks channels (2402+k MHz) to hop around. At least 20 must
// stay good. See Core v5.4 Vol 4 Part E section 7.3.46.
func (h *Host) SetAFHChannels(bad [79]bool) error {
	var m [10]byte
	good := 0
	for k := 0; k < 79; k++ {
		if !bad[k] {
			m[k/8] |= 1 << (k % 8)
			good++
		}
	}
	if good < 20 {
		return errors.New("hcihost: fewer than 20 channels left for frequency hopping")
	}
	_, err := h.Command(opSetAFHClassification, m[:])
	return err
}

// WiFiChannelBad marks the channels that a 20 MHz Wi-Fi channel (1-14) covers,
// plus 1 MHz each side.
func WiFiChannelBad(bad *[79]bool, wifi int) {
	var mhz int
	switch {
	case wifi >= 1 && wifi <= 13:
		mhz = 2407 + 5*wifi
	case wifi == 14:
		mhz = 2484
	default:
		return
	}
	for k := 0; k < 79; k++ {
		if f := 2402 + k; f >= mhz-11 && f <= mhz+11 {
			bad[k] = true
		}
	}
}

// SetScan sets whether others can connect to us and find us by inquiry.
func (h *Host) SetScan(connectable, discoverable bool) error {
	var scan byte
	if connectable {
		scan |= 0x02
	}
	if discoverable {
		scan |= 0x01
	}
	h.Discoverable = discoverable
	// While discoverable, scan more often and interlaced, or a radio that
	// shares time with Wi-Fi misses short inquiries.
	activity := []byte{0x00, 0x08, 0x12, 0x00} // 1.28 s, 11.25 ms
	scanType := byte(0x00)                     // standard
	if discoverable {
		activity = []byte{0x00, 0x02, 0x24, 0x00} // 320 ms, 22.5 ms
		scanType = 0x01                           // interlaced
	}
	if _, err := h.Command(opWriteInquiryScanActivity, activity); err != nil {
		return err
	}
	if _, err := h.Command(opWriteInquiryScanType, []byte{scanType}); err != nil {
		return err
	}
	_, err := h.Command(opWriteScanEnable, []byte{scan})
	return err
}

// SetName changes the name others see, after Init.
func (h *Host) SetName(name string) error {
	h.Name = name
	b := make([]byte, 248)
	copy(b, name)
	if _, err := h.Command(opWriteLocalName, b); err != nil {
		return err
	}
	_, err := h.Command(opWriteExtendedInquiry, eir(name, h.Services))
	return err
}

// eir is the extended inquiry response with the service UUIDs and the name.
// See Core v5.4 Vol 4 Part E section 7.3.56.
func eir(name string, uuids []uint16) []byte {
	b := make([]byte, 241) // FEC required, then 240 bytes
	i := 1
	if n := len(uuids); n > 0 && n <= 32 {
		b[i] = byte(1 + 2*n)
		b[i+1] = 0x03 // complete list of 16-bit service UUIDs
		for j, u := range uuids {
			b[i+2+2*j] = byte(u)
			b[i+3+2*j] = byte(u >> 8)
		}
		i += 2 + 2*n
	}
	if max := 240 - i - 1; len(name) > max {
		name = name[:max]
	}
	b[i] = byte(1 + len(name))
	b[i+1] = 0x09 // complete local name
	copy(b[i+2:], name)
	return b
}

func eirName(eir []byte) string {
	short := ""
	for i := 0; i+1 < len(eir); {
		n := int(eir[i])
		if n == 0 || i+1+n > len(eir) {
			break
		}
		switch eir[i+1] {
		case 0x09: // complete local name
			return string(eir[i+2 : i+1+n])
		case 0x08: // shortened local name
			short = string(eir[i+2 : i+1+n])
		}
		i += 1 + n
	}
	return short
}

func le16(b []byte) uint16 { return binary.LittleEndian.Uint16(b) }

func putLE16(b []byte, v uint16) { binary.LittleEndian.PutUint16(b, v) }

func handleParams(handle uint16) [2]byte { return [2]byte{byte(handle), byte(handle >> 8)} }

func addrOf(p []byte) classic.Addr {
	var a classic.Addr
	copy(a[:], p)
	return a
}
