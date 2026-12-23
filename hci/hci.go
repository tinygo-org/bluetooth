package hci

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"tinygo.org/x/bluetooth/ble"
)

const (
	OGFCommandPos = 10

	OGFLinkCtl     = 0x01
	OGFHostCtl     = 0x03
	OGFInfoParam   = 0x04
	OGFStatusParam = 0x05
	OGFLECtrl      = 0x08

	// OGFLinkCtl
	OCFDisconnect = 0x0006

	// OGFHostCtl
	OCFSetEventMask = 0x0001
	OCFReset        = 0x0003

	// OGFInfoParam
	OCFReadLocalVersion = 0x0001
	OCFReadBufferSize   = 0x0005
	OCFReadBDAddr       = 0x0009

	// OGFStatusParam
	OCFReadRSSI = 0x0005

	// OGFLECtrl
	OCFLEReadBufferSize           = 0x0002
	OCFLESetRandomAddress         = 0x0005
	OCFLESetAdvertisingParameters = 0x0006
	OCFLESetAdvertisingData       = 0x0008
	OCFLESetScanResponseData      = 0x0009
	OCFLESetAdvertiseEnable       = 0x000a
	OCFLESetScanParameters        = 0x000b
	OCFLESetScanEnable            = 0x000c
	OCFLECreateConn               = 0x000d
	OCFLECancelConn               = 0x000e
	OCFLEConnUpdate               = 0x0013
	OCFLEParamRequestReply        = 0x0020
	OCFLESetDataLength            = 0x0022

	leCommandEncrypt                  = 0x0017
	leCommandRandom                   = 0x0018
	leCommandLongTermKeyReply         = 0x001A
	leCommandLongTermKeyNegativeReply = 0x001B
	leCommandReadLocalP256            = 0x0025
	leCommandGenerateDHKeyV1          = 0x0026
	leCommandGenerateDHKeyV2          = 0x005E

	LEMetaConnComplete                   = 0x01
	LEMetaAdvertisingReport              = 0x02
	LEMetaConnectionUpdateComplete       = 0x03
	LEMetaReadRemoteUsedFeaturesComplete = 0x04
	LEMetaLongTermKeyRequest             = 0x05
	LEMetaRemoteConnParamReq             = 0x06
	LEMetaDataLengthChange               = 0x07
	LEMetaReadLocalP256Complete          = 0x08
	LEMetaGenerateDHKeyComplete          = 0x09
	LEMetaEnhancedConnectionComplete     = 0x0A
	LEMetaDirectAdvertisingReport        = 0x0B
	LEMetaPHYUpdateComplete              = 0x0C
	LEMetaExtendedAdvertisingReport      = 0x0D
	LEMetaChannelSelectionAlgorithm      = 0x14

	PacketCommand         = 0x01
	PacketACLData         = 0x02
	PacketSynchronousData = 0x03
	PacketEvent           = 0x04
	PacketSecurity        = 0x06

	EventDisconnComplete    = 0x05
	EventEncryptionChange   = 0x08
	EventCmdComplete        = 0x0e
	EventCmdStatus          = 0x0f
	EventHardwareError      = 0x10
	EventNumCompPkts        = 0x13
	EventReturnLinkKeys     = 0x15
	EventKeyRefreshComplete = 0x30
	EventLEMeta             = 0x3e

	ReasonRemoteUserTerminated = 0x13
	ReasonLowResources         = 0x14

	// StatusConnectionLimitExceeded marks a link dropped for a full table.
	// See Core v5.4 Vol 1 Part F section 2.9.
	StatusConnectionLimitExceeded = 0x09
)

const (
	hciACLLenPos = 4
	hciEvtLenPos = 2

	// The packet boundary flags of an ACL packet. See Core v5.4 Vol 4 Part E
	// section 5.4.2.
	aclFirstNonFlushable = 0x0000
	aclContinuing        = 0x1000

	// minACLLength is the smallest LE ACL data length a controller may
	// report. See Core v5.4 Vol 6 Part B section 4.5.10.
	minACLLength = 27

	CIDATT       = 0x0004
	bleCTL       = 0x0008
	CIDSignaling = 0x0005
	CIDSecurity  = 0x0006
)

var (
	ErrTimeout       = errors.New("bluetooth: HCI timeout")
	ErrUnknownEvent  = errors.New("bluetooth: HCI unknown event")
	ErrUnknown       = errors.New("bluetooth: HCI unknown error")
	ErrInvalidPacket = errors.New("bluetooth: HCI invalid packet")
	ErrHardware      = errors.New("bluetooth: HCI hardware error")
	ErrDisconnected  = errors.New("bluetooth: HCI connection closed")
	ErrCommandFailed = errors.New("bluetooth: HCI command failed")
	ErrInvalidParam  = errors.New("bluetooth: HCI invalid parameter")
)

// AdvertisementReport is one LE Advertising Report. The advertisement data is
// a fixed array rather than a slice, so that a report does not go on the heap.
type AdvertisementReport struct {
	NumReports  uint8
	Type        uint8
	AddressType uint8
	Address     [6]uint8
	DataLen     uint8
	Data        [31]uint8
	RSSI        int8
}

// ConnectionComplete is an LE Connection Complete or LE Enhanced Connection
// Complete event.
type ConnectionComplete struct {
	Status      uint8
	Handle      uint16
	Role        uint8
	AddressType uint8
	Address     [6]uint8
	Interval    uint16
	Timeout     uint16
}

// ConnectionEvent is a connection complete or a disconnection complete
// event. The adapter reads them in the order they arrived.
type ConnectionEvent struct {
	ConnectionComplete

	// Disconnected marks a Disconnection Complete event. Only Handle and
	// Reason are set then.
	Disconnected bool
	Reason       uint8
}

// The sizes of the event queues. They are fixed arrays, so that queuing an
// event does not allocate.
const (
	connEventQueueLen = 8
	advQueueLen       = 8
)

// MaxConnections is the number of connections the host tracks at once.
const MaxConnections = 4

// MaxRxPayload is the largest L2CAP payload the host reassembles from ACL
// fragments. It covers MaximumMTU for ATT and an MPS of up to 256 for a
// credit based channel.
const MaxRxPayload = 256

// DataLength is the largest link layer payload and transmit time in each
// direction of a connection.
type DataLength struct {
	MaxTxOctets uint16
	MaxTxTime   uint16
	MaxRxOctets uint16
	MaxRxTime   uint16
}

// The data length limits. See Core v5.4 Vol 4 Part E section 7.8.33 and Vol 6
// Part B section 4.5.10.
const (
	minDataLengthOctets = 0x001b
	maxDataLengthOctets = 0x00fb
	minDataLengthTime   = 0x0148
	maxDataLengthTime   = 0x4290
)

// aclConn is the ACL state of one connection.
type aclConn struct {
	handle      uint16
	pending     uint16
	dataLength  DataLength
	bredr       bool
	role        uint8
	peerType    uint8
	peer        [6]byte
	encrypted   bool
	smpTimedOut bool
	rxLen       int
	rx          [4 + MaxRxPayload]byte
}

type HCI struct {
	transport         Transport
	att               *ATT
	l2cap             *l2cap
	buf               []byte
	end               int
	pkt               []byte
	writebuf          []byte
	address           ble.MACAddress
	cmdCompleteOpcode uint16
	cmdCompleteStatus uint8
	cmdWaitOpcode     uint16
	cmdDone           bool
	cmdResponse       []byte
	cmdResp           [255]byte
	scanning          bool
	aclLen            uint16
	maxPkt            uint16
	pendingPkt        uint16
	brACLLen          uint16
	brMaxPkt          uint16
	brPendingPkt      uint16
	brRxLen           uint16
	maxACLLen         uint16
	leShared          bool
	conns             [MaxConnections]aclConn
	numConns          int
	droppedBREDR      uint16

	// pollMu lets one goroutine poll at a time. mu guards the read buffer,
	// the buffer counts, the connection table, the queues and the command
	// result. txMu guards the write buffer and keeps the fragments of a PDU
	// together. cmdMu lets one command wait at a time. Only pollMu is held
	// while a packet is handled.
	pollMu sync.Mutex
	mu     sync.Mutex
	txMu   sync.Mutex
	cmdMu  sync.Mutex

	// Queues rather than callbacks, because a callback for each event costs
	// about 2 kB of flash on TinyGo, and a callback would run inside Poll.
	connEvents    [connEventQueueLen]ConnectionEvent
	connEventHead int
	connEventLen  int
	advReports    [advQueueLen]AdvertisementReport
	advHead       int
	advLen        int
	secEvents     [securityEventQueueLen]SecurityEvent
	secEventHead  int
	secEventLen   int

	// smp is the pairing responder that EnablePairing sets. The poller
	// holds pollMu while it uses it.
	smp smpHandler

	eventHandler   func(event uint8, params []byte) (bool, error)
	leEventHandler func(subevent uint8, params []byte) (bool, error)
	aclHandler     func(handle uint16, start bool, data []byte) error

	// The timeouts and the delay between polls. A test shortens them so that
	// a timeout path finishes at once. They are unexported, because the
	// defaults are the only supported setting.
	commandTimeout  time.Duration
	responseTimeout time.Duration
	retryDelay      time.Duration
}

// NextAdvertisement takes the oldest queued advertising report and copies it
// into r. It returns false when the queue is empty. Reports that arrive while
// the queue is full are dropped.
func (h *HCI) NextAdvertisement(r *AdvertisementReport) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.advLen == 0 {
		return false
	}

	*r = h.advReports[h.advHead]
	h.advHead = (h.advHead + 1) % advQueueLen
	h.advLen--

	return true
}

// NextConnectionEvent takes the oldest queued connection or disconnection
// event. It returns false when the queue is empty.
func (h *HCI) NextConnectionEvent() (ConnectionEvent, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.connEventLen == 0 {
		return ConnectionEvent{}, false
	}

	ev := h.connEvents[h.connEventHead]
	h.connEventHead = (h.connEventHead + 1) % connEventQueueLen
	h.connEventLen--

	return ev, true
}

// queueAdvertisement returns the next free report in the queue, or nil when
// it is full. The caller holds mu.
func (h *HCI) queueAdvertisement() *AdvertisementReport {
	if h.advLen == advQueueLen {
		return nil
	}

	r := &h.advReports[(h.advHead+h.advLen)%advQueueLen]
	h.advLen++

	return r
}

func (h *HCI) queueConnectionEvent(ev ConnectionEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.connEventLen == connEventQueueLen {
		if debug {
			println("hci connection event queue full, dropping", ev.Handle)
		}
		return
	}

	h.connEvents[(h.connEventHead+h.connEventLen)%connEventQueueLen] = ev
	h.connEventLen++
}

// setEventHandler installs a handler for events that this package does not
// handle itself. The handler returns true when it consumed the event. This is
// the hook for controller specific events.
func (h *HCI) SetEventHandler(fn func(event uint8, params []byte) (bool, error)) {
	h.eventHandler = fn
}

// SetClassicACLHandler installs a handler for the ACL data of BR/EDR
// connections. It gets each fragment as it arrives, and must copy the data.
func (h *HCI) SetClassicACLHandler(fn func(handle uint16, start bool, data []byte) error) {
	h.aclHandler = fn
}

// setLeEventHandler installs a handler for LE meta subevents that this package
// does not handle itself. The handler returns true when it consumed the
// subevent.
func (h *HCI) SetLEEventHandler(fn func(subevent uint8, params []byte) (bool, error)) {
	h.leEventHandler = fn
}

// Stack is the HCI, L2CAP and ATT layers wired together on one transport.
type Stack struct {
	HCI *HCI
	ATT *ATT
}

// NewStack builds the protocol stack on a transport. Call Start on the HCI
// layer to bring the controller up.
func NewStack(t Transport) *Stack {
	h := newHCI(t)
	a := newATT(h)
	h.att = a
	h.l2cap = newL2CAP(h)

	return &Stack{HCI: h, ATT: a}
}

// Address returns the controller address, as last read by ReadBdAddr or set by
// SetRandomAddress.
func (h *HCI) Address() ble.MACAddress {
	return h.address
}

// CommandResponse returns the return parameters of the Command Complete event
// for the last command that waited, without the status byte. It is valid until
// the next command.
func (h *HCI) CommandResponse() []byte {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.cmdResponse
}

// CommandStatus returns the status of the Command Complete or Command Status
// event for the last command that waited.
func (h *HCI) CommandStatus() uint8 {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.cmdCompleteStatus
}

func newHCI(t Transport) *HCI {
	return &HCI{
		transport:       t,
		buf:             make([]byte, ReadBufferSize),
		pkt:             make([]byte, MaxPacketSize),
		writebuf:        make([]byte, 256),
		aclLen:          minACLLength,
		brACLLen:        minACLLength,
		droppedBREDR:    noHandle,
		commandTimeout:  3 * time.Second,
		responseTimeout: 10 * time.Second,
		retryDelay:      5 * time.Millisecond,
	}
}

func (h *HCI) Start() error {
	h.transport.StartRead()
	defer h.transport.EndRead()

	for {
		available := h.transport.Buffered()
		if available == 0 {
			return nil
		}

		// Discard whatever is left over. The read goes into the packet buffer
		// rather than a small scratch buffer because a packet oriented
		// transport hands back a whole packet at a time and fails the read
		// outright when it does not fit.
		aligned := alignUp4(available)
		if aligned > len(h.buf) {
			return ErrInvalidPacket
		}
		if _, err := h.transport.Read(h.buf[:aligned]); err != nil {
			return err
		}
	}
}

func (h *HCI) Stop() error {
	return nil
}

func (h *HCI) Reset() error {
	return h.SendCommand(OGFHostCtl<<10 | OCFReset)
}

// Poll reads from the transport and dispatches every complete packet. One
// goroutine polls at a time. A packet handler must not wait for a command,
// since that needs another poll.
func (h *HCI) Poll() error {
	h.pollMu.Lock()
	defer h.pollMu.Unlock()

	for {
		h.mu.Lock()
		pkt, err := h.nextPacket()
		h.mu.Unlock()
		if err != nil || pkt == nil {
			return err
		}

		switch err := h.dispatch(pkt); err {
		case nil:
		case ErrInvalidPacket, ErrUnknown, ErrUnknownEvent:
			// A bad packet must not stop the caller's poll loop.
			if debug {
				println("hci poll bad packet:", err.Error(), hex.EncodeToString(pkt))
			}
		default:
			return err
		}
	}
}

// nextPacket takes the first complete packet out of the read buffer, so that
// a send that waits for a controller buffer can read more while the packet is
// handled. It returns nil when there is no complete packet. The caller holds
// mu.
func (h *HCI) nextPacket() ([]byte, error) {
	for {
		noRoom, err := h.fill()
		if err != nil {
			return nil, err
		}

		n, err := packetLength(h.buf[:h.end], len(h.pkt))
		switch {
		case err != nil:
			if debug {
				println("hci poll unknown packet:", err.Error(), hex.EncodeToString(h.buf[:h.end]))
			}

			h.end = 0
			continue
		case n == 0 && noRoom:
			// The buffer holds an incomplete packet and there is no room left
			// to read the rest of it, so it can never be completed.
			if debug {
				println("hci poll buffer overflow", hex.EncodeToString(h.buf[:h.end]))
			}

			h.end = 0
			continue
		case n == 0:
			// Nothing complete yet. Keep what is here for the next poll.
			return nil, nil
		}

		pkt := h.pkt[:n]
		copy(pkt, h.buf[:n])
		h.end = copy(h.buf, h.buf[n:h.end])

		return pkt, nil
	}
}

// fill reads whatever the transport has, as long as it fits. It reports
// whether data is waiting that does not fit. The caller holds mu.
func (h *HCI) fill() (bool, error) {
	h.transport.StartRead()
	defer h.transport.EndRead()

	for {
		available := h.transport.Buffered()
		if available == 0 {
			return false, nil
		}

		// Read in 4 byte aligned chunks. A packet oriented transport hands
		// back a whole packet at a time and fails the read outright when it
		// does not fit, so only read when there is room for all of it and
		// leave the rest until the buffer has been drained.
		aligned := alignUp4(available)
		switch {
		case h.end+aligned <= len(h.buf):
			n, err := h.transport.Read(h.buf[h.end : h.end+aligned])
			if err != nil {
				return false, err
			}
			if n == 0 {
				return false, nil
			}
			h.end += n
		case h.end == 0:
			// There is nothing to drain, so this can never be read.
			if debug {
				println("hci poll packet too large:", available)
			}

			return false, ErrInvalidPacket
		default:
			return true, nil
		}
	}
}

// packetLength returns the length of the packet at the start of buf,
// including the packet type byte, or 0 when buf does not hold all of it yet.
// A packet longer than limit is invalid.
func packetLength(buf []byte, limit int) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}

	var n int
	switch buf[0] {
	case PacketACLData:
		if len(buf) <= hciACLLenPos {
			return 0, nil
		}
		n = hciACLLenPos + 1 + int(binary.LittleEndian.Uint16(buf[3:5]))
	case PacketEvent:
		if len(buf) <= hciEvtLenPos {
			return 0, nil
		}
		n = hciEvtLenPos + 1 + int(buf[hciEvtLenPos])
	case PacketSynchronousData:
		// Not used by BLE, so it is skipped.
		if len(buf) <= 3 {
			return 0, nil
		}
		n = 4 + int(buf[3])
	default:
		return 0, ErrUnknown
	}

	// The length comes off the wire, so it may be larger than the read
	// buffer can ever hold.
	if n > limit {
		return 0, ErrInvalidPacket
	}
	if len(buf) < n {
		return 0, nil
	}

	return n, nil
}

func (h *HCI) dispatch(pkt []byte) error {
	switch pkt[0] {
	case PacketACLData:
		if debug {
			println("hci acl data recv:", hex.EncodeToString(pkt))
		}

		return h.handleACLData(pkt[1:])
	case PacketEvent:
		if debug {
			println("hci event data recv:", hex.EncodeToString(pkt))
		}

		return h.handleEventData(pkt[1:])
	}

	return nil
}

// pollCompleted reads what the transport has and handles the Number Of
// Completed Packets events in it. Other packets stay for Poll. It never
// dispatches, so a send can call it while a packet is being handled.
func (h *HCI) pollCompleted() error {
	h.mu.Lock()
	defer h.mu.Unlock()

	// When queued packets fill the buffer, a completion behind them waits
	// until the send times out. Poll then drains them.
	if _, err := h.fill(); err != nil {
		return err
	}

	for pos := 0; pos < h.end; {
		n, err := packetLength(h.buf[pos:h.end], len(h.pkt))
		if err != nil || n == 0 {
			// Poll deals with a bad packet.
			return nil
		}

		if h.buf[pos] == PacketEvent && h.buf[pos+1] == EventNumCompPkts {
			if err := h.releaseCompleted(h.buf[pos+1 : pos+n]); err != nil {
				return err
			}

			copy(h.buf[pos:], h.buf[pos+n:h.end])
			h.end -= n
			continue
		}

		pos += n
	}

	return nil
}

// reserveBuffer waits until the controller has a free ACL buffer and counts
// it as used by the connection. Number Of Completed Packets frees buffers.
// See Core v5.4 Vol 4 Part E section 4.1.1.
func (h *HCI) reserveBuffer(handle uint16, tracked bool) error {
	start := time.Now()
	for {
		h.mu.Lock()
		if tracked && h.findConn(handle) == nil {
			// The connection dropped while the send waited.
			h.mu.Unlock()
			return ErrDisconnected
		}
		c := h.findConn(handle)
		pending, maxPkt := h.pool(c)
		if maxPkt == 0 || *pending < maxPkt {
			*pending++
			if c != nil {
				c.pending++
			}
			h.mu.Unlock()

			return nil
		}
		h.mu.Unlock()

		if err := h.pollCompleted(); err != nil {
			return err
		}
		if time.Since(start) > h.responseTimeout {
			return ErrTimeout
		}

		time.Sleep(h.retryDelay)
	}
}

// unreserveBuffer gives back a buffer that was reserved but not used.
func (h *HCI) unreserveBuffer(handle uint16) {
	h.mu.Lock()
	defer h.mu.Unlock()

	c := h.findConn(handle)
	pending, _ := h.pool(c)
	*pending -= min(1, *pending)
	if c != nil {
		c.pending -= min(1, c.pending)
	}
}

// pool returns the count of used controller buffers that a connection sends
// against, and their number. The caller holds mu.
func (h *HCI) pool(c *aclConn) (*uint16, uint16) {
	if c != nil && c.bredr && !h.leShared {
		return &h.brPendingPkt, h.brMaxPkt
	}

	return &h.pendingPkt, h.maxPkt
}

// findConn returns the entry of a connection. The caller holds mu, or is the
// poller, which is the only one that adds and removes entries.
func (h *HCI) findConn(handle uint16) *aclConn {
	for i := 0; i < h.numConns; i++ {
		if h.conns[i].handle == handle {
			return &h.conns[i]
		}
	}

	return nil
}

// addConn tracks an LE connection. It returns false when the table is full.
func (h *HCI) addConn(handle uint16) bool {
	return h.addConnType(handle, false)
}

// addBREDRConn tracks a BR/EDR ACL connection. It returns false when the
// table is full.
func (h *HCI) addBREDRConn(handle uint16) bool {
	return h.addConnType(handle, true)
}

func (h *HCI) addConnType(handle uint16, bredr bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.findConn(handle) != nil {
		return true
	}
	if h.numConns == len(h.conns) {
		return false
	}

	// Set the fields one by one. A composite literal of this size goes on the
	// heap on TinyGo.
	c := &h.conns[h.numConns]
	c.handle = handle
	c.pending = 0
	c.bredr = bredr
	c.encrypted = false
	c.smpTimedOut = false
	c.dataLength = DataLength{
		MaxTxOctets: minDataLengthOctets,
		MaxTxTime:   minDataLengthTime,
		MaxRxOctets: minDataLengthOctets,
		MaxRxTime:   minDataLengthTime,
	}
	c.rxLen = 0
	h.numConns++

	return true
}

// removeConn forgets a connection. The controller frees the buffers of
// packets that were still queued for it. See Core v5.4 Vol 4 Part E section
// 4.1.1.
func (h *HCI) removeConn(handle uint16) {
	h.mu.Lock()
	defer h.mu.Unlock()

	c := h.findConn(handle)
	if c == nil {
		return
	}

	pending, _ := h.pool(c)
	*pending -= min(c.pending, *pending)

	h.numConns--
	*c = h.conns[h.numConns]
	h.conns[h.numConns].handle = 0
	h.conns[h.numConns].pending = 0
	h.conns[h.numConns].bredr = false
	h.conns[h.numConns].rxLen = 0
}

// setPeer keeps the role and peer address of an LE connection.
func (h *HCI) setPeer(handle uint16, role, addrType uint8, addr [6]byte) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if c := h.findConn(handle); c != nil {
		c.role, c.peerType, c.peer = role, addrType, addr
	}
}

// isBREDR reports whether a handle is a tracked BR/EDR connection. The caller
// holds mu, or is the poller.
func (h *HCI) isBREDR(handle uint16) bool {
	c := h.findConn(handle)
	return c != nil && c.bredr
}

// DataLength returns the data length of a connection, as last reported by a
// Data Length Change event. It returns false for an unknown connection.
func (h *HCI) DataLength(handle uint16) (DataLength, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if c := h.findConn(handle); c != nil {
		return c.dataLength, true
	}

	return DataLength{}, false
}

// PendingPackets returns the number of ACL packets sent on a connection that
// the controller has not yet completed.
func (h *HCI) PendingPackets(handle uint16) uint16 {
	h.mu.Lock()
	defer h.mu.Unlock()

	if c := h.findConn(handle); c != nil {
		return c.pending
	}

	return 0
}

func (h *HCI) ReadBdAddr() error {
	// The return parameter is the six byte address, least significant byte
	// first, which is the order that MAC uses.
	var resp [6]byte
	_, n, err := h.sendCommand(OGFInfoParam<<OGFCommandPos|OCFReadBDAddr, nil, resp[:])
	if err != nil {
		return err
	}
	if n < len(resp) {
		return ErrInvalidPacket
	}

	copy(h.address.MAC[:], resp[:])

	return nil
}

func (h *HCI) SetRandomAddress(mac ble.MAC) error {
	if err := h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLESetRandomAddress, mac[:]); err != nil {
		return err
	}

	copy(h.address.MAC[:], mac[:])
	h.address.SetRandom(true)

	return nil
}

func (h *HCI) SetEventMask(eventMask uint64) error {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], eventMask)
	return h.SendCommandWithParams(OGFHostCtl<<OGFCommandPos|OCFSetEventMask, b[:])
}

// DefaultLEEventMask enables LE subevents 0x01 to 0x0A, PHY Update Complete
// (bit 11), Extended Advertising Report (bit 12) and Channel Selection
// Algorithm (bit 19). Bit n enables subevent n+1. See Core v5.4 Vol 4 Part E
// section 7.8.1.
const DefaultLEEventMask = 0x3ff | 1<<11 | 1<<12 | 1<<19

func (h *HCI) SetLEEventMask(eventMask uint64) error {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], eventMask)
	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|0x01, b[:])
}

// ReadLEBufferSize reads the size and number of the controller ACL buffers.
// A controller without LE buffers of its own reports zero, and then shares
// the buffers that Read Buffer Size reports. See Core v5.4 Vol 4 Part E
// section 7.8.2.
func (h *HCI) ReadLEBufferSize() error {
	// The return parameters are the packet length and the number of packets.
	var resp [7]byte
	_, n, err := h.sendCommand(OGFLECtrl<<OGFCommandPos|OCFLEReadBufferSize, nil, resp[:])
	if err != nil {
		return err
	}
	if n < 3 {
		return ErrInvalidPacket
	}

	pktLen := binary.LittleEndian.Uint16(resp[0:])
	maxPkt := uint16(resp[2])

	if pktLen == 0 || maxPkt == 0 {
		_, n, err := h.sendCommand(OGFInfoParam<<OGFCommandPos|OCFReadBufferSize, nil, resp[:])
		if err != nil {
			return err
		}
		if n < 7 {
			return ErrInvalidPacket
		}

		pktLen = binary.LittleEndian.Uint16(resp[0:])
		maxPkt = binary.LittleEndian.Uint16(resp[3:])

		h.mu.Lock()
		h.leShared = true
		h.mu.Unlock()
		h.setBREDRBufferSize(pktLen, maxPkt)
	}

	h.setBufferSize(pktLen, maxPkt)

	return nil
}

// ReadBufferSize reads the size and number of the controller BR/EDR ACL
// buffers. See Core v5.4 Vol 4 Part E section 7.4.5.
func (h *HCI) ReadBufferSize() error {
	// The ACL packet length, the SCO packet length, the number of ACL packets
	// and the number of SCO packets.
	var resp [7]byte
	_, n, err := h.sendCommand(OGFInfoParam<<OGFCommandPos|OCFReadBufferSize, nil, resp[:])
	if err != nil {
		return err
	}
	if n < 7 {
		return ErrInvalidPacket
	}

	pktLen := binary.LittleEndian.Uint16(resp[0:])
	h.setBREDRBufferSize(pktLen, binary.LittleEndian.Uint16(resp[3:]))
	h.brRxLen = pktLen

	return nil
}

func (h *HCI) setBREDRBufferSize(pktLen, maxPkt uint16) {
	pktLen = max(pktLen, minACLLength)
	pktLen = min(pktLen, h.aclLimit())

	h.txMu.Lock()
	h.brACLLen = pktLen
	h.txMu.Unlock()

	h.mu.Lock()
	h.brMaxPkt = maxPkt
	h.mu.Unlock()
}

// MaxACLRxLength is the largest ACL data length that the default read buffer
// takes.
const MaxACLRxLength = MaxPacketSize - 5

// HostBufferSize tells the controller the size and number of the host ACL
// buffers. See Core v5.4 Vol 4 Part E section 7.3.39. The size is the BR/EDR
// buffer size of the controller from ReadBufferSize, and the read buffer grows
// to take it. The CYW43439 sends packets that large whatever the host says.
func (h *HCI) HostBufferSize(numACL uint16) error {
	aclLen := max(h.brRxLen, MaxACLRxLength)
	h.growReadBuffer(int(aclLen))

	// The ACL packet length, the SCO packet length, the number of ACL packets
	// and the number of SCO packets. The ESP32 refuses 0 SCO packets.
	var b [7]byte
	binary.LittleEndian.PutUint16(b[0:], aclLen)
	b[2] = 0xff
	binary.LittleEndian.PutUint16(b[3:], numACL)
	b[5] = 1

	status, _, err := h.sendCommand(OGFHostCtl<<OGFCommandPos|OCFHostBufferSize, b[:], nil)
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrCommandFailed
	}

	return nil
}

// growReadBuffer makes the read and packet buffers take ACL packets with
// aclLen bytes of data. It keeps what the read buffer holds.
func (h *HCI) growReadBuffer(aclLen int) {
	size := hciACLLenPos + 1 + aclLen
	if size <= len(h.pkt) {
		return
	}

	h.pollMu.Lock()
	defer h.pollMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()

	buf := make([]byte, (size+TransportOverhead+3)&^3)
	h.end = copy(buf, h.buf[:h.end])
	h.buf = buf
	h.pkt = make([]byte, size)
}

func (h *HCI) setBufferSize(pktLen, maxPkt uint16) {
	if pktLen < minACLLength {
		pktLen = minACLLength
	}

	if limit := h.aclLimit(); pktLen > limit {
		pktLen = limit
	}

	h.txMu.Lock()
	h.aclLen = pktLen
	h.txMu.Unlock()

	h.mu.Lock()
	h.maxPkt = maxPkt
	h.mu.Unlock()
}

// aclLimit is the largest ACL fragment that fits in the write buffer after
// the 5 byte header, and within the limit of the transport.
func (h *HCI) aclLimit() uint16 {
	limit := uint16(len(h.writebuf) - 5)
	if h.maxACLLen != 0 {
		limit = min(limit, h.maxACLLen)
	}
	return limit
}

// SetMaxACLLength caps the ACL fragments that are sent to the controller, for
// a transport that takes smaller packets. Call it before the buffer sizes are
// read.
func (h *HCI) SetMaxACLLength(n uint16) {
	h.maxACLLen = max(n, minACLLength)
}

// BREDRDataLength returns the largest ACL fragment that is sent to the
// controller on a BR/EDR link.
func (h *HCI) BREDRDataLength() uint16 {
	h.txMu.Lock()
	defer h.txMu.Unlock()

	return h.brACLLen
}

// ACLDataLength returns the largest ACL fragment that is sent to the
// controller.
func (h *HCI) ACLDataLength() uint16 {
	h.txMu.Lock()
	defer h.txMu.Unlock()

	return h.aclLen
}

func (h *HCI) LESetScanEnable(enabled, duplicates bool) error {
	h.scanning = enabled

	var data [2]byte
	if enabled {
		data[0] = 1
	}
	if duplicates {
		data[1] = 1
	}

	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLESetScanEnable, data[:])
}

func (h *HCI) LESetScanParameters(typ uint8, interval, window uint16, ownBdaddrType, filter uint8) error {
	var data [7]byte
	data[0] = typ
	binary.LittleEndian.PutUint16(data[1:], interval)
	binary.LittleEndian.PutUint16(data[3:], window)
	data[5] = ownBdaddrType
	data[6] = filter

	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLESetScanParameters, data[:])
}

func (h *HCI) LESetAdvertiseEnable(enabled bool) error {
	var data [1]byte
	if enabled {
		data[0] = 1
	}

	return h.SendWithoutResponse(OGFLECtrl<<OGFCommandPos|OCFLESetAdvertiseEnable, data[:])
}

func (h *HCI) LESetAdvertisingParameters(minInterval, maxInterval uint16,
	advType, ownBdaddrType uint8,
	directBdaddrType uint8, directBdaddr [6]byte,
	chanMap, filter uint8) error {

	var b [15]byte
	binary.LittleEndian.PutUint16(b[0:], minInterval)
	binary.LittleEndian.PutUint16(b[2:], maxInterval)
	b[4] = advType
	b[5] = ownBdaddrType
	b[6] = directBdaddrType
	copy(b[7:], directBdaddr[:])
	b[13] = chanMap
	b[14] = filter

	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLESetAdvertisingParameters, b[:])
}

func (h *HCI) LESetAdvertisingData(data []byte) error {
	var b [32]byte
	b[0] = byte(len(data))
	copy(b[1:], data)

	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLESetAdvertisingData, b[:])
}

func (h *HCI) LESetScanResponseData(data []byte) error {
	var b [32]byte
	b[0] = byte(len(data))
	copy(b[1:], data)

	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLESetScanResponseData, b[:])
}

func (h *HCI) LECreateConn(interval, window uint16,
	initiatorFilter, peerBdaddrType uint8, peerBdaddr [6]byte, ownBdaddrType uint8,
	minInterval, maxInterval, latency, supervisionTimeout,
	minCeLength, maxCeLength uint16) error {

	var b [25]byte
	binary.LittleEndian.PutUint16(b[0:], interval)
	binary.LittleEndian.PutUint16(b[2:], window)
	b[4] = initiatorFilter
	b[5] = peerBdaddrType
	copy(b[6:], peerBdaddr[:])
	b[12] = ownBdaddrType
	binary.LittleEndian.PutUint16(b[13:], minInterval)
	binary.LittleEndian.PutUint16(b[15:], maxInterval)
	binary.LittleEndian.PutUint16(b[17:], latency)
	binary.LittleEndian.PutUint16(b[19:], supervisionTimeout)
	binary.LittleEndian.PutUint16(b[21:], minCeLength)
	binary.LittleEndian.PutUint16(b[23:], maxCeLength)

	status, _, err := h.sendCommand(OGFLECtrl<<OGFCommandPos|OCFLECreateConn, b[:], nil)
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrCommandFailed
	}

	return nil
}

func (h *HCI) LECancelConn() error {
	return h.SendCommand(OGFLECtrl<<OGFCommandPos | OCFLECancelConn)
}

func (h *HCI) LEConnUpdate(handle uint16, minInterval, maxInterval,
	latency, supervisionTimeout uint16) error {

	var b [14]byte
	binary.LittleEndian.PutUint16(b[0:], handle)
	binary.LittleEndian.PutUint16(b[2:], minInterval)
	binary.LittleEndian.PutUint16(b[4:], maxInterval)
	binary.LittleEndian.PutUint16(b[6:], latency)
	binary.LittleEndian.PutUint16(b[8:], supervisionTimeout)
	binary.LittleEndian.PutUint16(b[10:], 0x0004)
	binary.LittleEndian.PutUint16(b[12:], 0x0006)

	return h.SendCommandWithParams(OGFLECtrl<<OGFCommandPos|OCFLEConnUpdate, b[:])
}

// LESetDataLength suggests the largest link layer payload and transmit time
// for a connection. The controller reports the outcome with a Data Length
// Change event. See Core v5.4 Vol 4 Part E section 7.8.33.
func (h *HCI) LESetDataLength(handle, txOctets, txTime uint16) error {
	if txOctets < minDataLengthOctets || txOctets > maxDataLengthOctets ||
		txTime < minDataLengthTime || txTime > maxDataLengthTime {
		return ErrInvalidParam
	}

	var b [6]byte
	binary.LittleEndian.PutUint16(b[0:], handle)
	binary.LittleEndian.PutUint16(b[2:], txOctets)
	binary.LittleEndian.PutUint16(b[4:], txTime)

	status, _, err := h.sendCommand(OGFLECtrl<<OGFCommandPos|OCFLESetDataLength, b[:], nil)
	if err != nil {
		return err
	}
	if status != 0 {
		return ErrCommandFailed
	}

	return nil
}

func (h *HCI) Disconnect(handle uint16) error {
	var b [3]byte
	binary.LittleEndian.PutUint16(b[0:], handle)
	b[2] = ReasonRemoteUserTerminated

	return h.SendCommandWithParams(OGFLinkCtl<<OGFCommandPos|OCFDisconnect, b[:])
}

// disconnectWithoutResponse drops a connection from inside a packet handler,
// which cannot wait for the command to complete.
func (h *HCI) disconnectWithoutResponse(handle uint16, reason uint8) error {
	var b [3]byte
	binary.LittleEndian.PutUint16(b[0:], handle)
	b[2] = reason

	return h.SendWithoutResponse(OGFLinkCtl<<OGFCommandPos|OCFDisconnect, b[:])
}

func (h *HCI) SendCommand(opcode uint16) error {
	return h.SendCommandWithParams(opcode, []byte{})
}

func (h *HCI) SendCommandWithParams(opcode uint16, params []byte) error {
	_, _, err := h.sendCommand(opcode, params, nil)
	return err
}

// sendCommand sends a command and waits for it to complete. It copies the
// result while it still owns the command, so a later command cannot change it.
func (h *HCI) sendCommand(opcode uint16, params, resp []byte) (status uint8, n int, err error) {
	if debug {
		println("hci send command", opcode, hex.EncodeToString(params))
	}

	h.cmdMu.Lock()
	defer h.cmdMu.Unlock()

	h.mu.Lock()
	h.cmdWaitOpcode = opcode
	h.cmdDone = false
	h.cmdCompleteStatus = 0xff
	h.cmdResponse = h.cmdResp[:0]
	h.mu.Unlock()

	if err := h.writeCommand(opcode, params); err != nil {
		return 0, 0, err
	}

	start := time.Now()
	for {
		h.mu.Lock()
		if h.cmdDone {
			status, n = h.cmdCompleteStatus, copy(resp, h.cmdResponse)
			h.mu.Unlock()
			return status, n, nil
		}
		h.mu.Unlock()

		if err := h.Poll(); err != nil {
			return 0, 0, err
		}

		if time.Since(start) > h.commandTimeout {
			return 0, 0, ErrTimeout
		}
	}
}

// Command sends a command and waits for it to complete. It copies the return
// parameters after the status into resp, and returns the status and the number
// of bytes copied. A command answered by Command Status returns no parameters.
func (h *HCI) Command(opcode uint16, params, resp []byte) (status uint8, n int, err error) {
	return h.sendCommand(opcode, params, resp)
}

// SendWithoutResponse sends a command and does not wait for it to complete.
// A packet handler can use it.
func (h *HCI) SendWithoutResponse(opcode uint16, params []byte) error {
	if debug {
		println("hci send without response command", opcode, hex.EncodeToString(params))
	}

	return h.writeCommand(opcode, params)
}

func (h *HCI) writeCommand(opcode uint16, params []byte) error {
	h.txMu.Lock()
	defer h.txMu.Unlock()

	h.writebuf[0] = PacketCommand
	binary.LittleEndian.PutUint16(h.writebuf[1:], opcode)
	h.writebuf[3] = byte(len(params))
	copy(h.writebuf[4:], params)

	_, err := h.write(h.writebuf[:4+len(params)])

	return err
}

// SendACLPacket sends an L2CAP PDU on a connection. A PDU larger than the
// controller ACL data length goes out in fragments. See Core v5.4 Vol 4 Part E
// section 5.4.2.
func (h *HCI) SendACLPacket(handle, cid uint16, data []byte) error {
	if len(data) > 0xffff-4 {
		return errInvalidPayloadLength
	}

	var hdr [4]byte
	binary.LittleEndian.PutUint16(hdr[0:], uint16(len(data)))
	binary.LittleEndian.PutUint16(hdr[2:], cid)

	// The fragments of one PDU must not mix with those of another.
	h.txMu.Lock()
	defer h.txMu.Unlock()

	h.mu.Lock()
	tracked := h.findConn(handle) != nil
	aclLen := h.aclLen
	if h.isBREDR(handle) {
		aclLen = h.brACLLen
	}
	h.mu.Unlock()

	total := len(hdr) + len(data)
	flags := uint16(aclFirstNonFlushable)
	for sent := 0; sent < total; {
		n := min(total-sent, int(aclLen))

		h.writebuf[0] = PacketACLData
		binary.LittleEndian.PutUint16(h.writebuf[1:], handle&0x0fff|flags)
		binary.LittleEndian.PutUint16(h.writebuf[3:], uint16(n))

		p := h.writebuf[5 : 5+n]
		c := 0
		if sent < len(hdr) {
			c = copy(p, hdr[sent:])
		}
		copy(p[c:], data[sent+c-len(hdr):])

		if debug {
			println("hci send acl data", handle, cid, hex.EncodeToString(h.writebuf[:5+n]))
		}

		if err := h.reserveBuffer(handle, tracked); err != nil {
			return err
		}

		if _, err := h.write(h.writebuf[:5+n]); err != nil {
			h.unreserveBuffer(handle)
			return err
		}

		sent += n
		flags = aclContinuing
	}

	return nil
}

func (h *HCI) write(buf []byte) (int, error) {
	return h.transport.Write(buf)
}

// handleACLData reassembles L2CAP PDUs from ACL fragments. A start fragment
// carries the L2CAP length and continuations append to it. See Core v5.4 Vol 4
// Part E section 5.4.2 and Vol 3 Part A section 7.2.
func (h *HCI) handleACLData(buf []byte) error {
	if len(buf) < 4 {
		return ErrInvalidPacket
	}

	hdr := binary.LittleEndian.Uint16(buf[0:])
	handle := hdr & 0x0fff
	dlen := int(binary.LittleEndian.Uint16(buf[2:]))
	if 4+dlen > len(buf) {
		if debug {
			println("invalid acl payload length", dlen, len(buf))
		}
		return ErrInvalidPacket
	}
	data := buf[4 : 4+dlen]

	c := h.findConn(handle)

	// A BR/EDR link carries L2CAP with its own channels and MTU, so its
	// fragments go to the classic stack as they are.
	if c != nil && c.bredr {
		if h.aclHandler == nil {
			return nil
		}

		return h.aclHandler(handle, hdr&0x3000 != aclContinuing, data)
	}

	if hdr&0x3000 == aclContinuing {
		if c == nil || c.rxLen == 0 {
			if debug {
				println("acl continuation without a start", handle)
			}
			return ErrInvalidPacket
		}
		if c.rxLen+len(data) > len(c.rx) {
			c.rxLen = 0
			return ErrInvalidPacket
		}

		c.rxLen += copy(c.rx[c.rxLen:], data)

		return h.rxComplete(c)
	}

	// A start fragment drops any partial PDU before it.
	if c != nil {
		c.rxLen = 0
	}

	if len(data) >= 4 {
		n := 4 + int(binary.LittleEndian.Uint16(data[0:]))
		switch {
		case len(data) == n:
			return h.handleL2CAP(handle, data)
		case len(data) > n:
			return ErrInvalidPacket
		}
	}

	if c == nil || len(data) > len(c.rx) {
		return ErrInvalidPacket
	}

	c.rxLen = copy(c.rx[:], data)

	return h.rxComplete(c)
}

// rxComplete hands the PDU of a connection up once all of it has arrived.
func (h *HCI) rxComplete(c *aclConn) error {
	if c.rxLen < 4 {
		return nil
	}

	n := 4 + int(binary.LittleEndian.Uint16(c.rx[0:]))
	switch {
	case n > len(c.rx), c.rxLen > n:
		if debug {
			println("acl reassembly overflow", c.handle, n, c.rxLen)
		}
		c.rxLen = 0
		return ErrInvalidPacket
	case c.rxLen < n:
		return nil
	}

	c.rxLen = 0

	return h.handleL2CAP(c.handle, c.rx[:n])
}

// handleL2CAP routes a whole L2CAP PDU, header included, by its channel.
func (h *HCI) handleL2CAP(handle uint16, pdu []byte) error {
	cid := binary.LittleEndian.Uint16(pdu[2:])

	switch cid {
	case CIDATT:
		return h.att.handleData(handle, pdu[4:])
	case CIDSignaling:
		if debug {
			println("signaling cid", cid, hex.EncodeToString(pdu))
		}

		return h.l2cap.handleData(handle, pdu[4:])
	case CIDSecurity:
		return h.handleSMP(handle, pdu[4:])
	default:
		if debug {
			println("unknown acl data cid", cid)
		}
	}

	return nil
}

func (h *HCI) handleEventData(buf []byte) error {
	// Every event has at least an event code and a parameter length byte.
	if len(buf) < 2 {
		return ErrInvalidPacket
	}

	evt := buf[0]
	plen := buf[1]

	switch evt {
	case EventDisconnComplete:
		if debug {
			println("EventDisconnComplete")
		}

		if len(buf) < 5 {
			return ErrInvalidPacket
		}

		handle := binary.LittleEndian.Uint16(buf[3:]) & 0x0fff
		h.mu.Lock()
		bredr := h.isBREDR(handle) || handle == h.droppedBREDR
		if handle == h.droppedBREDR {
			h.droppedBREDR = noHandle
		}
		h.mu.Unlock()
		if bredr {
			h.removeConn(handle)
			return h.otherEvent(evt, buf)
		}

		h.removeConn(handle)
		h.att.removeConnection(handle)
		h.l2cap.removeConnection(handle)
		if h.smp != nil {
			h.smp.disconnected(handle)
		}

		ev := ConnectionEvent{Disconnected: true}
		ev.Handle = handle
		// The reason follows the handle. A well formed event always carries
		// it, but the length comes off the wire.
		if len(buf) > 5 {
			ev.Reason = buf[5]
		}
		h.queueConnectionEvent(ev)

		return h.LESetAdvertiseEnable(true)

	case EventEncryptionChange:
		if debug {
			println("EventEncryptionChange")
		}

		// The status, handle and encryption enabled. See Core v5.4 Vol 4
		// Part E section 7.7.8.
		if len(buf) < 6 {
			return ErrInvalidPacket
		}
		handle := binary.LittleEndian.Uint16(buf[3:]) & 0x0fff
		if h.isBREDR(handle) {
			return h.otherEvent(evt, buf)
		}

		return h.handleEncryptionChange(buf[2], handle, buf[5] != 0)

	case EventKeyRefreshComplete:
		// The status and handle. See Core v5.4 Vol 4 Part E section 7.7.39.
		if len(buf) < 5 {
			return ErrInvalidPacket
		}
		handle := binary.LittleEndian.Uint16(buf[3:]) & 0x0fff
		if h.isBREDR(handle) {
			return h.otherEvent(evt, buf)
		}

		return h.handleEncryptionChange(buf[2], handle, true)

	case EventConnComplete:
		if debug {
			println("EventConnComplete", hex.EncodeToString(buf))
		}

		// The status, handle, address, link type and encryption mode. See
		// Core v5.4 Vol 4 Part E section 7.7.3.
		if len(buf) < 13 {
			return ErrInvalidPacket
		}

		if buf[2] == 0 && buf[11] == linkTypeACL {
			handle := binary.LittleEndian.Uint16(buf[3:]) & 0x0fff
			if !h.addBREDRConn(handle) {
				// The table is full, so drop the link and report it as failed.
				buf[2] = StatusConnectionLimitExceeded
				h.mu.Lock()
				h.droppedBREDR = handle
				h.mu.Unlock()
				if err := h.disconnectWithoutResponse(handle, ReasonLowResources); err != nil {
					return err
				}
			}
		}

		return h.otherEvent(evt, buf)

	case EventCmdComplete:
		if len(buf) < 6 || int(plen)+2 > len(buf) {
			return ErrInvalidPacket
		}

		// The event parameters are the number of allowed command packets, the
		// opcode and the status, followed by the return parameters of the
		// command. Keep a copy of the return parameters, since the packet
		// buffer is reused by the next poll.
		h.mu.Lock()
		h.cmdCompleteOpcode = binary.LittleEndian.Uint16(buf[3:])
		if h.cmdCompleteOpcode == h.cmdWaitOpcode && !h.cmdDone {
			h.cmdDone = true
			h.cmdCompleteStatus = buf[5]
			n := 0
			if plen > 4 {
				n = copy(h.cmdResp[:], buf[6:plen+2])
			}
			h.cmdResponse = h.cmdResp[:n]
		}
		h.mu.Unlock()

		if debug {
			println("EventCmdComplete", binary.LittleEndian.Uint16(buf[3:]), buf[5])
		}

		return nil

	case EventCmdStatus:
		if len(buf) < 6 {
			return ErrInvalidPacket
		}

		h.mu.Lock()
		h.cmdCompleteOpcode = binary.LittleEndian.Uint16(buf[4:])
		if h.cmdCompleteOpcode == h.cmdWaitOpcode && !h.cmdDone {
			h.cmdDone = true
			h.cmdCompleteStatus = buf[2]
			h.cmdResponse = h.cmdResp[:0]
		}
		h.mu.Unlock()

		if debug {
			println("EventCmdStatus", binary.LittleEndian.Uint16(buf[4:]), buf[2])
		}

		return nil

	case EventNumCompPkts:
		return h.handleNumCompPkts(buf)

	case EventLEMeta:
		if debug {
			println("EventLEMeta")
		}

		// An LE meta event has at least a subevent code.
		if len(buf) < 3 {
			return ErrInvalidPacket
		}

		switch buf[2] {
		case LEMetaConnComplete, LEMetaEnhancedConnectionComplete:
			if debug {
				if buf[2] == LEMetaConnComplete {
					println("LEMetaConnComplete", hex.EncodeToString(buf))
				} else {
					println("LEMetaEnhancedConnectionComplete", hex.EncodeToString(buf))
				}
			}

			// The enhanced variant carries two extra addresses before the
			// connection interval, so it needs a longer event.
			minLen := 20
			if buf[2] == LEMetaEnhancedConnectionComplete {
				minLen = 32
			}
			if len(buf) < minLen {
				if debug {
					println("invalid connection complete length", len(buf))
				}
				return ErrInvalidPacket
			}

			var ev ConnectionEvent
			ev.Status = buf[3]
			ev.Handle = binary.LittleEndian.Uint16(buf[4:]) & 0x0fff
			ev.Role = buf[6]
			ev.AddressType = buf[7]
			copy(ev.Address[0:], buf[8:14])

			switch buf[2] {
			case LEMetaConnComplete:
				ev.Interval = binary.LittleEndian.Uint16(buf[14:])
				ev.Timeout = binary.LittleEndian.Uint16(buf[18:])
			case LEMetaEnhancedConnectionComplete:
				ev.Interval = binary.LittleEndian.Uint16(buf[26:])
				ev.Timeout = binary.LittleEndian.Uint16(buf[30:])
			}

			// A failed connection, such as a cancelled LE Create Connection,
			// has no handle to track.
			if ev.Status == 0 {
				if !h.addConn(ev.Handle) {
					// The table is full, so drop the link and report it as
					// failed. See Core v5.4 Vol 4 Part E section 7.1.6.
					ev.Status = StatusConnectionLimitExceeded
					h.queueConnectionEvent(ev)

					return h.disconnectWithoutResponse(ev.Handle, ReasonLowResources)
				}
				h.setPeer(ev.Handle, ev.Role, ev.AddressType, ev.Address)
				h.att.addConnection(ev.Handle)
			}
			h.queueConnectionEvent(ev)

			if ev.Status != 0 {
				return nil
			}
			if err := h.l2cap.addConnection(ev.Handle, ev.Role, ev.Interval, ev.Timeout); err != nil {
				return err
			}

			return h.LESetAdvertiseEnable(false)

		case LEMetaAdvertisingReport:
			// Validate the whole report before the handler runs, so a
			// truncated one is never reported. The fixed part is 13 bytes (up
			// to and including the data length), followed by the
			// advertisement data and one RSSI byte.
			if len(buf) < 13 {
				if debug {
					println("invalid advertising report length", len(buf))
				}
				return ErrInvalidPacket
			}

			eirLength := buf[12]

			// Note: the length must be computed as an int. Doing the
			// arithmetic on the uint8 eirLength would wrap around.
			if eirLength > 31 || 13+int(eirLength)+1 > len(buf) {
				if debug {
					println("invalid packet length", eirLength, len(buf))
				}
				return ErrInvalidPacket
			}

			h.mu.Lock()
			if r := h.queueAdvertisement(); r != nil {
				*r = AdvertisementReport{
					NumReports:  buf[3],
					Type:        buf[4],
					AddressType: buf[5],
					DataLen:     eirLength,
				}
				copy(r.Address[0:], buf[6:12])
				copy(r.Data[0:eirLength], buf[13:13+eirLength])

				// TODO: handle multiple reports
				if r.NumReports == 0x01 {
					r.RSSI = int8(buf[13+int(eirLength)])
				}
			}
			h.mu.Unlock()

			if debug {
				println("LEMetaAdvertisingReport", plen, buf[3], buf[4], buf[5], eirLength)
			}

			return nil

		case LEMetaLongTermKeyRequest:
			if debug {
				println("LEMetaLongTermKeyRequest")
			}

			return h.handleLTKRequest(buf)

		case LEMetaRemoteConnParamReq:
			if debug {
				println("LEMetaRemoteConnParamReq")
			}

			if len(buf) < 13 {
				return ErrInvalidPacket
			}

			connectionHandle := binary.LittleEndian.Uint16(buf[3:])
			intervalMin := binary.LittleEndian.Uint16(buf[5:])
			intervalMax := binary.LittleEndian.Uint16(buf[7:])
			latency := binary.LittleEndian.Uint16(buf[9:])
			timeOut := binary.LittleEndian.Uint16(buf[11:])

			var b [14]byte
			binary.LittleEndian.PutUint16(b[0:], connectionHandle)
			binary.LittleEndian.PutUint16(b[2:], intervalMin)
			binary.LittleEndian.PutUint16(b[4:], intervalMax)
			binary.LittleEndian.PutUint16(b[6:], latency)
			binary.LittleEndian.PutUint16(b[8:], timeOut)
			binary.LittleEndian.PutUint16(b[10:], 0x000F)
			binary.LittleEndian.PutUint16(b[12:], 0x0FFF)

			return h.SendWithoutResponse(OGFLECtrl<<10|OCFLEParamRequestReply, b[:])

		case LEMetaConnectionUpdateComplete:
			if debug {
				println("LEMetaConnectionUpdateComplete")
			}

		case LEMetaReadLocalP256Complete:
			if debug {
				println("LEMetaReadLocalP256Complete")
			}

		case LEMetaGenerateDHKeyComplete:
			if debug {
				println("LEMetaGenerateDHKeyComplete")
			}

		case LEMetaPHYUpdateComplete, LEMetaExtendedAdvertisingReport, LEMetaChannelSelectionAlgorithm:
			// Enabled by DefaultLEEventMask but not used yet. They go to the
			// handler if there is one, and are not an error otherwise.
			if h.leEventHandler != nil {
				if _, err := h.leEventHandler(buf[2], buf[3:]); err != nil {
					return err
				}
			}

		case LEMetaDataLengthChange:
			if debug {
				println("LEMetaDataLengthChange", hex.EncodeToString(buf))
			}

			// The handle and four lengths. See Core v5.4 Vol 4 Part E
			// section 7.7.65.7.
			if len(buf) < 13 {
				return ErrInvalidPacket
			}

			handle := binary.LittleEndian.Uint16(buf[3:]) & 0x0fff

			h.mu.Lock()
			if c := h.findConn(handle); c != nil {
				c.dataLength = DataLength{
					MaxTxOctets: binary.LittleEndian.Uint16(buf[5:]),
					MaxTxTime:   binary.LittleEndian.Uint16(buf[7:]),
					MaxRxOctets: binary.LittleEndian.Uint16(buf[9:]),
					MaxRxTime:   binary.LittleEndian.Uint16(buf[11:]),
				}
			}
			h.mu.Unlock()

		default:
			if debug {
				println("unknown metaevent", buf[2], buf[3], buf[4], buf[5])
			}

			if h.leEventHandler != nil {
				handled, err := h.leEventHandler(buf[2], buf[3:])
				if err != nil {
					return err
				}
				if handled {
					return nil
				}
			}

			return ErrUnknownEvent
		}
	case EventHardwareError:
		if debug {
			println("EventHardwareError", hex.EncodeToString(buf))
		}

		return ErrUnknownEvent

	default:
		return h.otherEvent(evt, buf)
	}

	return nil
}

// otherEvent hands an event that this package does not handle itself to the
// event handler.
func (h *HCI) otherEvent(evt uint8, buf []byte) error {
	if h.eventHandler == nil {
		return nil
	}

	_, err := h.eventHandler(evt, buf[2:])

	return err
}

func (h *HCI) handleNumCompPkts(buf []byte) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	return h.releaseCompleted(buf)
}

// releaseCompleted applies a Number Of Completed Packets event. The caller
// holds mu.
func (h *HCI) releaseCompleted(buf []byte) error {
	if debug {
		println("EventNumCompPkts", hex.EncodeToString(buf))
	}
	if len(buf) < 3 {
		return ErrInvalidPacket
	}

	// The handle count comes off the wire, so make sure the event is actually
	// long enough to hold that many entries.
	c := int(buf[2])
	if 3+c*4 > len(buf) {
		return ErrInvalidPacket
	}

	for i := 0; i < c; i++ {
		handle := binary.LittleEndian.Uint16(buf[3+i*4:]) & 0x0fff
		n := binary.LittleEndian.Uint16(buf[5+i*4:])

		conn := h.findConn(handle)
		if conn != nil {
			conn.pending -= min(n, conn.pending)
		}
		pending, _ := h.pool(conn)
		*pending -= min(n, *pending)
	}

	if debug {
		println("EventNumCompPkts", h.pendingPkt)
	}

	return nil
}
