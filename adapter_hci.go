//go:build hci || ninafw || cyw43439 || espradio || arduino_uno_r4_wifi

package bluetooth

import (
	"sync"
	"time"

	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/hci"
)

// hciAdapter represents the implementation for the connection to the HCI controller.
type hciAdapter struct {
	hciport hci.Transport
	hci     *hci.HCI
	att     *hci.ATT

	isDefault bool
	scanning  bool
	scanType  ScanType

	connectHandler func(device Device, state ConnectionState)

	pairingCompleteHandler func(device Device, err error)

	// devicesMu guards connectedDevices. Take it after connectMu, never
	// before.
	devicesMu            sync.Mutex
	connectedDevices     []Device
	notificationsStarted bool
	charWriteHandlers    []charWriteHandler

	eventLoopStarted bool

	classic *hcihost.Host

	// Connection callbacks run on their own goroutine, so that a callback can
	// call Connect while the event loop goes on.
	connCallbacks chan connCallback

	// The pending Connect. connectMu guards it and the fields of each attempt.
	connectMu      sync.Mutex
	connectAttempt *connectAttempt
}

// connectAttempt is one call to Connect. The event loop registers the device
// and hands it over. A zero device means the attempt failed.
type connectAttempt struct {
	address Address
	done    bool
	device  Device
}

// connCallback is a connection change, or with pairing set a pairing result.
type connCallback struct {
	device  Device
	state   ConnectionState
	pairing bool
	err     error
}

// connCallbackQueueLen is the number of connection callbacks that can wait.
// More are dropped, so that a slow callback cannot stop the event loop.
const connCallbackQueueLen = 16

func (a *Adapter) enable() error {
	if err := a.hci.Start(); err != nil {
		if debug {
			println("error starting HCI:", err.Error())
		}
		return err
	}

	if err := a.hci.Reset(); err != nil {
		if debug {
			println("error resetting HCI:", err.Error())
		}

		return err
	}

	time.Sleep(150 * time.Millisecond)

	if err := a.hci.SetEventMask(0x3FFFFFFFFFFFFFFF); err != nil {
		return err
	}

	if err := a.hci.SetLEEventMask(hci.DefaultLEEventMask); err != nil {
		return err
	}

	if err := a.hci.ReadLEBufferSize(); err != nil {
		return err
	}

	if !a.eventLoopStarted {
		a.eventLoopStarted = true
		a.connCallbacks = make(chan connCallback, connCallbackQueueLen)
		go a.callbackLoop()
		go a.eventLoop()
	}

	return nil
}

// eventLoop is the only goroutine that polls when nothing waits for the
// controller. It hands connection events to Connect and the connect handler.
func (a *Adapter) eventLoop() {
	for {
		if err := a.hci.Poll(); err != nil {
			if debug {
				println("error polling:", err.Error())
			}
		}

		a.handleConnectionEvents()
		a.handleSecurityEvents()

		time.Sleep(eventLoopDelay)
	}
}

// eventLoopDelay is the pause between polls of the event loop.
const eventLoopDelay = time.Millisecond

func (a *Adapter) callbackLoop() {
	for c := range a.connCallbacks {
		if c.pairing {
			if h := a.pairingCompleteHandler; h != nil {
				h(c.device, c.err)
			}
		} else if h := a.connectHandler; h != nil {
			h(c.device, c.state)
		}
	}
}

// queueCallback never blocks. It drops the callback when the queue is full.
func (a *Adapter) queueCallback(d Device, state ConnectionState) {
	select {
	case a.connCallbacks <- connCallback{device: d, state: state}:
	default:
		if debug {
			println("connection callback queue full, dropping", d.handle)
		}
	}
}

// queuePairingCallback never blocks. It drops the callback when the queue is
// full.
func (a *Adapter) queuePairingCallback(d Device, err error) {
	select {
	case a.connCallbacks <- connCallback{device: d, pairing: true, err: err}:
	default:
		if debug {
			println("connection callback queue full, dropping pairing result", d.handle)
		}
	}
}

func (a *Adapter) handleConnectionEvents() {
	for {
		ev, ok := a.hci.NextConnectionEvent()
		if !ok {
			return
		}

		if ev.Disconnected {
			a.handleDisconnection(ev.Handle, ev.Reason)
			continue
		}

		if d, ok := a.completeConnect(&ev.ConnectionComplete); ok {
			if d.deviceInternal != nil {
				a.queueCallback(d, ConnectionState{Connected: true})
			}
			continue
		}

		if ev.Status != 0 {
			continue
		}

		if ev.Role == hciRoleCentral {
			// Connect gave up on this one before it completed.
			if debug {
				println("disconnecting abandoned connection", ev.Handle)
			}
			a.hci.Disconnect(ev.Handle)
			continue
		}

		d := a.newDevice(Address{
			NewMACAddress(makeAddress(ev.Address), ev.AddressType == GAPAddressTypeRandomStatic),
		}, ev.Handle)
		d.role = RolePeripheral
		a.addConnection(d)
		a.updateAdvertising(true, d.Role())

		a.queueCallback(d, ConnectionState{Connected: true})
	}
}

func (a *Adapter) newDevice(address Address, handle uint16) Device {
	return Device{
		Address: address,
		deviceInternal: &deviceInternal{
			adapter:                   a,
			handle:                    handle,
			mtu:                       defaultMTU,
			notificationRegistrations: make([]notificationRegistration, 0),
		},
	}
}

// hciRoleCentral is the role of a connection that this device initiated. See
// Core v5.4 Vol 4 Part E section 7.7.65.1.
const hciRoleCentral = 0x00

// completeConnect hands a connection complete event to a pending Connect, and
// reports whether it took it. It registers the device of a new connection, and
// frees the slot so that the next Connect can start at once.
func (a *Adapter) completeConnect(ev *hci.ConnectionComplete) (Device, bool) {
	a.connectMu.Lock()
	defer a.connectMu.Unlock()

	att := a.connectAttempt
	if att == nil {
		return Device{}, false
	}

	// Only a link that came up, even if it was dropped at once for a full
	// table, carries a usable role and address.
	up := ev.Status == 0 || ev.Status == hci.StatusConnectionLimitExceeded
	if up && (ev.Role != hciRoleCentral || ev.Address != makeNINAAddress(att.address.MAC)) {
		return Device{}, false
	}

	att.done = true
	a.connectAttempt = nil
	if ev.Status != 0 {
		return Device{}, true
	}

	att.device = a.newDevice(att.address, ev.Handle)
	att.device.role = RoleCentral
	a.addConnection(att.device)

	return att.device, true
}

func (a *Adapter) handleDisconnection(handle uint16, reason uint8) {
	// A disconnect can end a pairing. Its result needs the device, so deliver
	// it first.
	a.deliverSecurityEvents()

	d := a.findConnection(handle)
	if d.deviceInternal == nil {
		d = Device{
			deviceInternal: &deviceInternal{
				adapter: a,
				handle:  handle,
			},
		}
	}
	a.removeConnection(d)

	a.updateAdvertising(false, d.Role())

	a.queueCallback(d, ConnectionState{Err: disconnectError(reason)})
}

// updateAdvertising continues the advertisement after a connection change, if
// the app wants that.
func (a *hciAdapter) updateAdvertising(connected bool, role Role) {
	a.devicesMu.Lock()
	room := len(a.connectedDevices) < hci.MaxConnections
	a.devicesMu.Unlock()

	if err := defaultAdvertisement.connectionChanged(room, connected, role); err != nil && debug {
		println("could not resume advertising:", err.Error())
	}
}

func (a *hciAdapter) Address() (MACAddress, error) {
	var empty MAC
	if a.hci.Address().MAC != empty {
		return a.hci.Address(), nil
	}

	if err := a.hci.ReadBdAddr(); err != nil {
		return MACAddress{}, err
	}

	return a.hci.Address(), nil
}

// ScanType selects whether the scanner transmits while scanning.
type ScanType uint8

const (
	// ScanTypeActive sends a SCAN_REQ to advertisers that allow it, so scan
	// response data (usually the complete local name) is reported as well.
	// This is the default.
	ScanTypeActive ScanType = iota

	// ScanTypePassive only listens. It uses less power and does not reveal the
	// scanner's presence, but misses scan response data.
	ScanTypePassive
)

// hciValue returns the scan_type field for HCI LE Set Scan Parameters.
func (t ScanType) hciValue() uint8 {
	if t == ScanTypePassive {
		return 0x00
	}
	return 0x01
}

// SetScanType sets the scan type used by Scan. Call it before Scan; changing it
// during a scan takes effect on the next call to Scan.
func (a *Adapter) SetScanType(t ScanType) {
	a.scanType = t
}

// SetRandomAddress sets the random static address that the controller uses.
func (a *Adapter) SetRandomAddress(mac MAC) error {
	return a.hci.SetRandomAddress(mac)
}

// initStack builds the protocol stack on a transport.
func (a *hciAdapter) initStack(port hci.Transport) {
	stack := hci.NewStack(port)
	a.hci = stack.HCI
	a.att = stack.ATT
}

// Convert a NINA MAC address into a Go MAC address.
func makeAddress(mac [6]uint8) MAC {
	return MAC{
		uint8(mac[0]),
		uint8(mac[1]),
		uint8(mac[2]),
		uint8(mac[3]),
		uint8(mac[4]),
		uint8(mac[5]),
	}
}

// Convert a Go MAC address into a NINA MAC Address.
func makeNINAAddress(mac MAC) [6]uint8 {
	return [6]uint8{
		uint8(mac[0]),
		uint8(mac[1]),
		uint8(mac[2]),
		uint8(mac[3]),
		uint8(mac[4]),
		uint8(mac[5]),
	}
}

func (a *hciAdapter) startNotifications() {
	if a.notificationsStarted {
		return
	}

	if debug {
		println("starting notifications...")
	}

	a.notificationsStarted = true

	// The event loop queues notifications. This goroutine calls the
	// callbacks, so that a callback can wait for the controller.
	go func() {
		for not := range a.att.Notifications() {
			if debug {
				println("notification received", not.ConnectionHandle, not.Handle, not.Data)
			}

			d := a.findConnection(not.ConnectionHandle)
			if d.deviceInternal == nil {
				if debug {
					println("no device found for handle", not.ConnectionHandle)
				}
				continue
			}

			n := d.findNotificationRegistration(not.Handle)
			if n == nil {
				if debug {
					println("no notification registered for handle", not.Handle)
				}
				continue
			}

			if n.callback != nil {
				n.callback(not.Data)
			}
		}
	}()
}

func (a *hciAdapter) addConnection(d Device) {
	a.devicesMu.Lock()
	defer a.devicesMu.Unlock()

	a.connectedDevices = append(a.connectedDevices, d)
}

func (a *hciAdapter) removeConnection(d Device) {
	a.devicesMu.Lock()
	defer a.devicesMu.Unlock()

	for i := range a.connectedDevices {
		if d.handle == a.connectedDevices[i].handle {
			a.connectedDevices[i] = a.connectedDevices[len(a.connectedDevices)-1]
			a.connectedDevices[len(a.connectedDevices)-1] = Device{}
			a.connectedDevices = a.connectedDevices[:len(a.connectedDevices)-1]

			return
		}
	}
}

func (a *hciAdapter) findConnection(handle uint16) Device {
	a.devicesMu.Lock()
	defer a.devicesMu.Unlock()

	for _, d := range a.connectedDevices {
		if d.handle == handle {
			if debug {
				println("found device", handle, d.Address.String(), "with notifications registered", len(d.notificationRegistrations))
			}

			return d
		}
	}

	return Device{}
}

// charWriteHandler contains a handler->callback mapping for characteristic
// writes.
type charWriteHandler struct {
	handle   uint16
	callback func(connection Connection, offset int, value []byte)
}

// getCharWriteHandler returns a characteristic write handler if one matches the
// handle, or nil otherwise.
func (a *Adapter) getCharWriteHandler(handle uint16) *charWriteHandler {
	for i := range a.charWriteHandlers {
		h := &a.charWriteHandlers[i]
		if h.handle == handle {
			return h
		}
	}

	return nil
}
