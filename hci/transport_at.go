package hci

import (
	"bytes"
	"errors"
	"runtime"
	"strconv"
	"sync"
	"time"
)

var (
	errATError = errors.New("bluetooth: AT bridge returned ERROR")
	errATParse = errors.New("bluetooth: AT bridge parse error")
	errATNoHCI = errors.New("bluetooth: AT+HCIBEGIN failed, bridge firmware may be older than 0.2.0")
)

const (
	atRxBufSize = 1024

	// Cap Buffered at 4 so h.end + alignUp4(available) fits ReadBufferSize (264)
	// for any incomplete packet up to MaxPacketSize - 1 (257).
	atMaxReadChunk = 4

	atLineBufSize    = 64
	atMaxPayloadSize = 1 << 20

	atProbeAttempts          = 10
	atDefaultProbeTimeout    = 500 * time.Millisecond
	atDefaultHCIProbeTimeout = 300 * time.Millisecond
	atDefaultBeginTimeout    = 3 * time.Second
	atDefaultReadTimeout     = time.Second
	// Exceeds the 5 s write loop in uno-r4-wifi-usb-bridge cmds_ble_bridge.h.
	atDefaultWriteTimeout = 6 * time.Second

	// Yield for about 2.5 ms on the RA4M1 while a reply is normally due, then
	// sleep so the CPU can idle. A counter keeps readByte's stack frame small.
	atReplySpins = 200
	atReplySleep = time.Millisecond

	// SERIAL_AT TX buffer size in uno-r4-wifi-usb-bridge UNOR4USBBridge.ino.
	atFlushLimit = 8192
)

const atHCIResetOpcode = OGFHostCtl<<OGFCommandPos | OCFReset

var (
	atCmdProbe    = []byte("AT\r\n")
	atCmdBegin    = []byte("AT+HCIBEGIN\r\n")
	atCmdRead     = []byte("AT+HCIREAD\r\n")
	atHCIResetPkt = []byte{PacketCommand, byte(atHCIResetOpcode & 0xff), byte(atHCIResetOpcode >> 8), 0x00}
	atTokenOK     = []byte("OK")
	atTokenErr    = []byte("ERROR")
)

// ATSerial is the UART subset needed by ATTransport.
type ATSerial interface {
	Buffered() int
	ReadByte() (byte, error)
	Write(p []byte) (int, error)
}

var _ Transport = (*ATTransport)(nil)

// ATTransport carries HCI packets over the Arduino UNO R4 WiFi ESP32-S3 bridge
// AT protocol defined in uno-r4-wifi-usb-bridge UNOR4USBBridge/cmds_ble_bridge.h.
type ATTransport struct {
	port ATSerial

	probeTimeout    time.Duration
	hciProbeTimeout time.Duration
	beginTimeout    time.Duration
	readTimeout     time.Duration
	writeTimeout    time.Duration

	mu       sync.Mutex
	coldBoot bool
	polled   bool
	rpos     int
	rlen     int
	readErr  error
	rx       [atRxBufSize]byte
	line     [atLineBufSize]byte
	scratch  [32]byte
}

// NewATTransport returns an ATTransport bound to port. Call Open before using
// it with an HCI stack.
func NewATTransport(port ATSerial) *ATTransport {
	return &ATTransport{
		port:            port,
		probeTimeout:    atDefaultProbeTimeout,
		hciProbeTimeout: atDefaultHCIProbeTimeout,
		beginTimeout:    atDefaultBeginTimeout,
		readTimeout:     atDefaultReadTimeout,
		writeTimeout:    atDefaultWriteTimeout,
	}
}

// SetColdBoot tells the next Open that the bridge has just powered up, so it
// sends AT+HCIBEGIN without probing for an active session first.
func (t *ATTransport) SetColdBoot() {
	t.mu.Lock()
	t.coldBoot = true
	t.mu.Unlock()
}

// Open waits for the AT bridge to respond and starts the BLE HCI bridge if it
// is not already active from an earlier RA4M1 run.
func (t *ATTransport) Open() error {
	t.mu.Lock()
	err := t.openLocked()
	t.mu.Unlock()
	return err
}

func (t *ATTransport) openLocked() error {
	t.polled = false
	t.rpos = 0
	t.rlen = 0
	t.readErr = nil

	if err := t.probeAT(); err != nil {
		return err
	}

	cold := t.coldBoot
	t.coldBoot = false
	if !cold {
		// On firmware 0.6.1 a second AT+HCIBEGIN breaks VHCI reads and AT+HCIEND
		// hangs atTask, so probe with HCI Reset first to reuse an active session.
		if t.probeActiveHCI() {
			return nil
		}
		// Before AT+HCIBEGIN the probe write fails an assert and the bridge
		// reboots, so wait for it to answer again.
		if err := t.probeAT(); err != nil {
			return err
		}
	}

	if err := t.execStatus(atCmdBegin, t.beginTimeout); err != nil {
		// Bridge firmware before 0.2.0 has no HCI commands and answers ERROR.
		if err == errATError {
			return errATNoHCI
		}
		return err
	}
	return nil
}

func (t *ATTransport) probeAT() error {
	var err error
	for i := 0; i < atProbeAttempts; i++ {
		if err = t.execStatus(atCmdProbe, t.probeTimeout); err == nil {
			return nil
		}
	}
	return err
}

func (t *ATTransport) probeActiveHCI() bool {
	if err := t.writePacketLocked(atHCIResetPkt, t.hciProbeTimeout); err != nil {
		return false
	}

	deadline := time.Now().Add(t.hciProbeTimeout)
	for time.Now().Before(deadline) {
		n, err := t.readHCI(deadline)
		if err != nil {
			return false
		}
		if hasResetComplete(t.rx[:n]) {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func hasResetComplete(buf []byte) bool {
	for pos := 0; pos < len(buf); {
		n, err := packetLength(buf[pos:], MaxPacketSize)
		if err != nil || n == 0 {
			return false
		}
		pkt := buf[pos : pos+n]
		if len(pkt) >= 7 &&
			pkt[0] == PacketEvent &&
			pkt[1] == EventCmdComplete &&
			pkt[4] == byte(atHCIResetOpcode&0xff) &&
			pkt[5] == byte(atHCIResetOpcode>>8) {
			return true
		}
		pos += n
	}
	return false
}

// StartRead allows the next empty Buffered call to poll the bridge once.
func (t *ATTransport) StartRead() {
	t.mu.Lock()
	t.polled = false
	t.mu.Unlock()
}

// EndRead completes a read burst.
func (t *ATTransport) EndRead() {}

// Buffered returns the number of staged HCI bytes ready to read, polling the
// bridge at most once per StartRead burst when the local staging buffer is empty.
func (t *ATTransport) Buffered() int {
	t.mu.Lock()
	n := t.bufferedLocked()
	t.mu.Unlock()
	return n
}

func (t *ATTransport) bufferedLocked() int {
	if t.readErr != nil {
		return 1
	}
	if n := t.rlen - t.rpos; n > 0 {
		return min(n, atMaxReadChunk)
	}
	if t.polled {
		return 0
	}

	t.polled = true
	n, err := t.readHCI(time.Now().Add(t.readTimeout))
	if err != nil {
		t.readErr = err
		return 1
	}
	t.rpos = 0
	t.rlen = n
	return min(n, atMaxReadChunk)
}

// Read copies staged HCI bytes into buf.
func (t *ATTransport) Read(buf []byte) (int, error) {
	t.mu.Lock()
	if t.readErr != nil {
		err := t.readErr
		t.readErr = nil
		t.mu.Unlock()
		return 0, err
	}
	if t.rpos >= t.rlen {
		t.mu.Unlock()
		return 0, nil
	}

	n := copy(buf, t.rx[t.rpos:t.rlen])
	t.rpos += n
	if t.rpos == t.rlen {
		t.rpos = 0
		t.rlen = 0
	}
	t.mu.Unlock()
	return n, nil
}

// Write sends one HCI packet to the bridge via AT+HCIWRITE.
func (t *ATTransport) Write(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}

	t.mu.Lock()
	err := t.writePacketLocked(buf, t.writeTimeout)
	t.mu.Unlock()
	if err != nil {
		return 0, err
	}
	return len(buf), nil
}

func (t *ATTransport) writePacketLocked(buf []byte, timeout time.Duration) error {
	t.flushInput()
	hdr := append(t.scratch[:0], "AT+HCIWRITE="...)
	hdr = strconv.AppendInt(hdr, int64(len(buf)), 10)
	hdr = append(hdr, '\r', '\n')

	if err := t.writeAll(hdr); err != nil {
		return err
	}
	if err := t.writeAll(buf); err != nil {
		return err
	}
	return t.waitStatus(time.Now().Add(timeout), true)
}

func (t *ATTransport) execStatus(cmd []byte, timeout time.Duration) error {
	t.flushInput()
	if err := t.writeAll(cmd); err != nil {
		return err
	}
	return t.waitStatus(time.Now().Add(timeout), true)
}

func (t *ATTransport) writeAll(p []byte) error {
	for len(p) > 0 {
		n, err := t.port.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return errATError
		}
		p = p[n:]
	}
	return nil
}

func (t *ATTransport) flushInput() {
	for i := 0; i < atFlushLimit && t.port.Buffered() > 0; i++ {
		if _, err := t.port.ReadByte(); err != nil {
			return
		}
	}
}

func (t *ATTransport) readByte(deadline time.Time, yield bool) (byte, error) {
	spins := 0
	for t.port.Buffered() == 0 {
		if time.Now().After(deadline) {
			return 0, ErrTimeout
		}
		if !yield {
			continue
		}
		if spins < atReplySpins {
			spins++
			runtime.Gosched()
		} else {
			time.Sleep(atReplySleep)
		}
	}
	return t.port.ReadByte()
}

func (t *ATTransport) readLine(deadline time.Time, yieldFirst bool) ([]byte, error) {
	n := 0
	overflow := false
	yield := yieldFirst
	for {
		c, err := t.readByte(deadline, yield)
		if err != nil {
			return nil, err
		}
		// Drain the rest of the frame tightly so SCI1 does not overrun.
		yield = false
		if c == '\n' {
			if overflow {
				return nil, errATParse
			}
			if n > 0 && t.line[n-1] == '\r' {
				n--
			}
			return t.line[:n], nil
		}
		if n < len(t.line) {
			t.line[n] = c
			n++
		} else {
			overflow = true
		}
	}
}

func (t *ATTransport) waitStatus(deadline time.Time, yieldFirst bool) error {
	for {
		line, err := t.readLine(deadline, yieldFirst)
		if err != nil {
			return err
		}
		yieldFirst = false

		// +HCIBEGIN and +HCIEND omit CRLF before OK, see cmds_ble_bridge.h.
		if len(line) > 0 && line[0] == '+' {
			if i := bytes.IndexByte(line, ':'); i >= 0 {
				line = bytes.TrimSpace(line[i+1:])
			}
		}
		if bytes.Equal(line, atTokenOK) {
			return nil
		}
		if bytes.Equal(line, atTokenErr) {
			return errATError
		}
	}
}

// readHCI executes AT+HCIREAD and reads "+HCIREAD: <n>|<n bytes>OK\r\n" into t.rx.
func (t *ATTransport) readHCI(deadline time.Time) (int, error) {
	t.flushInput()
	if err := t.writeAll(atCmdRead); err != nil {
		return 0, err
	}

	for {
		c, err := t.readByte(deadline, true)
		if err != nil {
			return 0, err
		}
		if c == '+' {
			break
		}
		if c == 'E' {
			line, err := t.readLine(deadline, false)
			if err != nil {
				return 0, err
			}
			if bytes.Equal(line, atTokenErr[1:]) {
				return 0, errATError
			}
			return 0, errATParse
		}
	}

	for {
		c, err := t.readByte(deadline, false)
		if err != nil {
			return 0, err
		}
		if c == ':' {
			break
		}
		if c == '\n' {
			return 0, errATParse
		}
	}

	size := 0
	digits := 0
	for {
		c, err := t.readByte(deadline, false)
		if err != nil {
			return 0, err
		}
		if c == '|' {
			if digits == 0 {
				return 0, errATParse
			}
			break
		}
		if c == ' ' && digits == 0 {
			continue
		}
		if c < '0' || c > '9' {
			return 0, errATParse
		}
		size = size*10 + int(c-'0')
		digits++
		if size > atMaxPayloadSize {
			return 0, errATParse
		}
	}

	n := 0
	for i := 0; i < size; i++ {
		c, err := t.readByte(deadline, false)
		if err != nil {
			return 0, err
		}
		if i < len(t.rx) {
			t.rx[i] = c
			n++
		}
	}

	if err := t.waitStatus(deadline, false); err != nil {
		return 0, err
	}

	if size > len(t.rx) {
		n = completeHCIPrefix(t.rx[:n])
	}
	return n, nil
}

// completeHCIPrefix returns the length of the longest prefix of buf holding
// complete HCI packets.
func completeHCIPrefix(buf []byte) int {
	pos := 0
	for pos < len(buf) {
		n, err := packetLength(buf[pos:], MaxPacketSize)
		if err != nil || n == 0 {
			break
		}
		pos += n
	}
	return pos
}
