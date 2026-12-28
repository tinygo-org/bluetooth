package hci

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeATBridge mimics the UNOR4USBBridge chAT server over ATSerial.
type fakeATBridge struct {
	mu sync.Mutex

	// rx holds bytes queued from the bridge to the host.
	rx []byte

	// tx accumulates host writes until a complete AT command and payload arrive.
	tx        []byte
	wantRaw   int
	rawHeader string

	// Log of commands received by the bridge.
	cmds []string

	// Inbound HCI bytes queued on the bridge for AT+HCIREAD.
	hciIn []byte

	// Outbound HCI packets received via AT+HCIWRITE.
	hciOut [][]byte

	// Scripted overrides for testing errors and boot delays.
	probeDrop   int
	readErr     bool
	writeErr    bool
	writeDrop   bool
	noHCI       bool
	onHCIWrite  func(pkt []byte) []byte
	interleaved bool
}

func (f *fakeATBridge) Buffered() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rx)
}

func (f *fakeATBridge) ReadByte() (byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.rx) == 0 {
		return 0, errors.New("empty")
	}
	b := f.rx[0]
	f.rx = f.rx[1:]
	return b, nil
}

func (f *fakeATBridge) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.tx = append(f.tx, p...)
	f.processLocked()
	return len(p), nil
}

func (f *fakeATBridge) processLocked() {
	for {
		if f.wantRaw > 0 {
			if len(f.tx) < f.wantRaw {
				return
			}
			payload := append([]byte(nil), f.tx[:f.wantRaw]...)
			f.tx = f.tx[f.wantRaw:]
			f.wantRaw = 0
			f.cmds = append(f.cmds, f.rawHeader)
			f.hciOut = append(f.hciOut, payload)

			if f.writeDrop {
				f.writeDrop = false
				continue
			}
			if f.writeErr {
				f.writeErr = false
				f.rx = append(f.rx, "ERROR\r\n"...)
				continue
			}
			if f.onHCIWrite != nil {
				if reply := f.onHCIWrite(payload); len(reply) > 0 {
					f.hciIn = append(f.hciIn, reply...)
				}
			}
			f.rx = append(f.rx, "OK\r\n"...)
			continue
		}

		idx := bytes.IndexByte(f.tx, '\n')
		if idx < 0 {
			return
		}
		line := f.tx[:idx]
		f.tx = f.tx[idx+1:]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		cmd := string(line)

		switch {
		case f.noHCI && strings.HasPrefix(cmd, "AT+HCI"):
			f.cmds = append(f.cmds, cmd)
			f.rx = append(f.rx, "ERROR\r\n"...)

		case cmd == "AT":
			f.cmds = append(f.cmds, cmd)
			if f.probeDrop > 0 {
				f.probeDrop--
				continue
			}
			f.rx = append(f.rx, "OK\r\n"...)

		case cmd == "AT+HCIBEGIN":
			f.cmds = append(f.cmds, cmd)
			f.rx = append(f.rx, "+HCIBEGIN: OK\r\n"...)

		case cmd == "AT+HCIREAD":
			f.cmds = append(f.cmds, cmd)
			if f.readErr {
				f.readErr = false
				f.rx = append(f.rx, "ERROR\r\n"...)
				continue
			}
			f.rx = append(f.rx, "+HCIREAD: "...)
			f.rx = strconv.AppendInt(f.rx, int64(len(f.hciIn)), 10)
			f.rx = append(f.rx, '|')
			f.rx = append(f.rx, f.hciIn...)
			f.hciIn = f.hciIn[:0]
			f.rx = append(f.rx, "OK\r\n"...)

		case bytes.HasPrefix(line, []byte("AT+HCIWRITE=")):
			n, err := strconv.Atoi(string(line[len("AT+HCIWRITE="):]))
			if err != nil || n <= 0 {
				f.interleaved = true
				f.rx = append(f.rx, "ERROR\r\n"...)
				continue
			}
			f.rawHeader = cmd
			f.wantRaw = n

		default:
			f.interleaved = true
			f.cmds = append(f.cmds, cmd)
			f.rx = append(f.rx, "ERROR\r\n"...)
		}
	}
}

func newTestATTransport(f *fakeATBridge) *ATTransport {
	t := NewATTransport(f)
	t.probeTimeout = 5 * time.Millisecond
	t.hciProbeTimeout = 20 * time.Millisecond
	t.beginTimeout = 50 * time.Millisecond
	t.readTimeout = 50 * time.Millisecond
	t.writeTimeout = 50 * time.Millisecond
	return t
}

func TestATTransportOpenColdBoot(t *testing.T) {
	// Before AT+HCIBEGIN, bridge 0.6.1 fails an assert on AT+HCIWRITE and
	// reboots without a reply.
	f := &fakeATBridge{probeDrop: 2, writeDrop: true}
	tr := newTestATTransport(f)
	tr.writeTimeout = 5 * time.Second

	start := time.Now()
	if err := tr.Open(); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if d := time.Since(start); d >= tr.writeTimeout {
		t.Fatalf("Open took %v, want under writeTimeout %v", d, tr.writeTimeout)
	}

	want := []string{"AT", "AT", "AT", "AT+HCIWRITE=4", "AT", "AT+HCIBEGIN"}
	if len(f.cmds) != len(want) {
		t.Fatalf("cmds = %v, want %v", f.cmds, want)
	}
	for i := range want {
		if f.cmds[i] != want[i] {
			t.Fatalf("cmds[%d] = %q, want %q", i, f.cmds[i], want[i])
		}
	}
}

func TestATTransportOpenOldFirmware(t *testing.T) {
	// Bridge firmware before 0.2.0 answers ERROR to every AT+HCI command.
	f := &fakeATBridge{noHCI: true}
	tr := newTestATTransport(f)

	if err := tr.Open(); err != errATNoHCI {
		t.Fatalf("Open = %v, want %v", err, errATNoHCI)
	}
}

func TestATTransportOpenSetColdBoot(t *testing.T) {
	f := &fakeATBridge{}
	tr := newTestATTransport(f)
	tr.SetColdBoot()

	if err := tr.Open(); err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	want := []string{"AT", "AT+HCIBEGIN"}
	if len(f.cmds) != len(want) {
		t.Fatalf("cmds = %v, want %v", f.cmds, want)
	}
	for i := range want {
		if f.cmds[i] != want[i] {
			t.Fatalf("cmds[%d] = %q, want %q", i, f.cmds[i], want[i])
		}
	}

	// SetColdBoot only applies to the next Open.
	f.cmds = nil
	f.writeDrop = true
	if err := tr.Open(); err != nil {
		t.Fatalf("second Open failed: %v", err)
	}
	if len(f.cmds) < 2 || f.cmds[1] != "AT+HCIWRITE=4" {
		t.Fatalf("second Open cmds = %v, want HCI Reset probe", f.cmds)
	}
}

func TestATTransportOpenWarmResetRecovery(t *testing.T) {
	// Simulate an already-active bridge session with a stale event ahead of
	// the HCI Reset Command Complete event.
	f := &fakeATBridge{
		hciIn: event(0xFE, 1, 2, 3),
		onHCIWrite: func(pkt []byte) []byte {
			if len(pkt) >= 4 && pkt[0] == PacketCommand {
				opcode := binary.LittleEndian.Uint16(pkt[1:3])
				return commandComplete(opcode, 0)
			}
			return nil
		},
	}
	tr := newTestATTransport(f)

	if err := tr.Open(); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	want := []string{"AT", "AT+HCIWRITE=4", "AT+HCIREAD"}
	if len(f.cmds) != len(want) {
		t.Fatalf("cmds = %v, want %v", f.cmds, want)
	}
	for i := range want {
		if f.cmds[i] != want[i] {
			t.Fatalf("cmds[%d] = %q, want %q", i, f.cmds[i], want[i])
		}
	}
}

func TestATTransportEmptyPollOncePerBurst(t *testing.T) {
	f := &fakeATBridge{}
	tr := newTestATTransport(f)

	tr.StartRead()
	if got := tr.Buffered(); got != 0 {
		t.Fatalf("first Buffered() = %d, want 0", got)
	}
	if got := tr.Buffered(); got != 0 {
		t.Fatalf("second Buffered() = %d, want 0", got)
	}
	tr.EndRead()

	if len(f.cmds) != 1 || f.cmds[0] != "AT+HCIREAD" {
		t.Fatalf("cmds = %v, want [AT+HCIREAD]", f.cmds)
	}
}

func TestATTransportBinaryPayloadWithEmbeddedTokens(t *testing.T) {
	payload := append([]byte{PacketEvent, 0xFF, 16}, []byte("\r\nOK\r\nERROR\r\n+HC")...)
	f := &fakeATBridge{hciIn: append([]byte(nil), payload...)}
	tr := newTestATTransport(f)

	tr.StartRead()
	var got []byte
	for {
		avail := tr.Buffered()
		if avail == 0 {
			break
		}
		chunk := make([]byte, alignUp4(avail))
		n, err := tr.Read(chunk)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		got = append(got, chunk[:n]...)
	}
	// Trailing Buffered in same StartRead burst must not issue another AT+HCIREAD.
	if avail := tr.Buffered(); avail != 0 {
		t.Fatalf("trailing Buffered() = %d, want 0", avail)
	}
	tr.EndRead()

	if !bytes.Equal(got, payload) {
		t.Fatalf("Read = %x, want %x", got, payload)
	}
	if len(f.cmds) != 1 {
		t.Fatalf("cmds = %v, want 1 AT+HCIREAD", f.cmds)
	}
}

func TestATTransportLargeBurst(t *testing.T) {
	// Build two 200-byte HCI events (400 bytes total > ReadBufferSize 264).
	var burst []byte
	for i := 0; i < 2; i++ {
		params := bytes.Repeat([]byte{byte(0xA0 + i)}, 197)
		burst = append(burst, event(0xFE, params...)...)
	}
	if len(burst) != 400 {
		t.Fatalf("test burst len = %d, want 400", len(burst))
	}

	f := &fakeATBridge{hciIn: append([]byte(nil), burst...)}
	tr := newTestATTransport(f)

	tr.StartRead()
	var gotAll []byte
	for {
		avail := tr.Buffered()
		if avail == 0 {
			break
		}
		if avail > atMaxReadChunk {
			t.Fatalf("Buffered() = %d, want <= %d", avail, atMaxReadChunk)
		}
		chunk := make([]byte, alignUp4(avail))
		n, err := tr.Read(chunk)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		gotAll = append(gotAll, chunk[:n]...)
	}
	tr.EndRead()

	if !bytes.Equal(gotAll, burst) {
		t.Fatalf("reassembled burst differs from input")
	}

	// Verify the same 400-byte burst drives HCI.Poll without ErrInvalidPacket.
	f.mu.Lock()
	f.hciIn = append([]byte(nil), burst...)
	f.mu.Unlock()
	stack := NewStack(tr)
	var seen int
	stack.HCI.SetEventHandler(func(code uint8, params []byte) (bool, error) {
		if code == 0xFE && len(params) == 197 {
			seen++
			return true, nil
		}
		return false, nil
	})
	if err := stack.HCI.Poll(); err != nil {
		t.Fatalf("HCI.Poll failed on 400-byte burst: %v", err)
	}
	if seen != 2 {
		t.Fatalf("dispatched %d events, want 2", seen)
	}

	// Verify a max-size 258-byte event split at 257 + 1 bytes across two polls.
	maxEvt := event(0xFC, bytes.Repeat([]byte{0x5A}, 255)...)
	if len(maxEvt) != MaxPacketSize {
		t.Fatalf("maxEvt len = %d, want %d", len(maxEvt), MaxPacketSize)
	}
	var gotMax int
	stack.HCI.SetEventHandler(func(code uint8, params []byte) (bool, error) {
		if code == 0xFC && len(params) == 255 {
			gotMax++
			return true, nil
		}
		return false, nil
	})
	f.mu.Lock()
	f.hciIn = append([]byte(nil), maxEvt[:len(maxEvt)-1]...)
	f.mu.Unlock()
	if err := stack.HCI.Poll(); err != nil {
		t.Fatalf("Poll first fragment failed: %v", err)
	}
	f.mu.Lock()
	f.hciIn = append(append([]byte(nil), maxEvt[len(maxEvt)-1:]...), event(0xFC, bytes.Repeat([]byte{0x5B}, 255)...)...)
	f.mu.Unlock()
	if err := stack.HCI.Poll(); err != nil {
		t.Fatalf("Poll second fragment failed: %v", err)
	}
	if gotMax != 2 {
		t.Fatalf("split max-size events dispatched = %d, want 2", gotMax)
	}
}

func TestATTransportOverflowTrimsToPacketBoundary(t *testing.T) {
	// 12 * 100-byte events = 1200 bytes (> atRxBufSize 1024).
	// The first 10 packets (1000 bytes) fit, and packet 11 is cut off at 1024.
	var huge []byte
	for i := 0; i < 12; i++ {
		params := bytes.Repeat([]byte{byte(i)}, 97)
		huge = append(huge, event(0xFD, params...)...)
	}
	if len(huge) != 1200 {
		t.Fatalf("huge len = %d, want 1200", len(huge))
	}

	f := &fakeATBridge{hciIn: huge}
	tr := newTestATTransport(f)
	stack := NewStack(tr)

	var seen []byte
	stack.HCI.SetEventHandler(func(code uint8, params []byte) (bool, error) {
		if code == 0xFD && len(params) == 97 {
			seen = append(seen, params[0])
			return true, nil
		}
		return false, nil
	})

	if err := stack.HCI.Poll(); err != nil {
		t.Fatalf("first Poll failed: %v", err)
	}
	if len(seen) != 10 {
		t.Fatalf("got %d complete events from overflow burst, want 10", len(seen))
	}

	// Follow-up AT+HCIREAD must remain synchronized with the bridge.
	f.mu.Lock()
	f.hciIn = event(0xFD, bytes.Repeat([]byte{0x77}, 97)...)
	f.mu.Unlock()

	if err := stack.HCI.Poll(); err != nil {
		t.Fatalf("follow-up Poll failed: %v", err)
	}
	if len(seen) != 11 || seen[10] != 0x77 {
		t.Fatalf("follow-up event not received cleanly: seen=%v", seen)
	}
}

func TestATTransportReadErrorPropagation(t *testing.T) {
	f := &fakeATBridge{readErr: true}
	tr := newTestATTransport(f)

	tr.StartRead()
	if got := tr.Buffered(); got != 1 {
		t.Fatalf("Buffered() on read error = %d, want 1", got)
	}
	if _, err := tr.Read(make([]byte, 4)); !errors.Is(err, errATError) {
		t.Fatalf("Read() error = %v, want %v", err, errATError)
	}
	tr.EndRead()
}

// zeroAllocATSerial replies with "OK\r\n" after the payload write without allocating.
type zeroAllocATSerial struct {
	reply [4]byte
	rpos  int
	rlen  int
	body  bool
}

func (z *zeroAllocATSerial) Buffered() int { return z.rlen - z.rpos }

func (z *zeroAllocATSerial) ReadByte() (byte, error) {
	b := z.reply[z.rpos]
	z.rpos++
	return b, nil
}

func (z *zeroAllocATSerial) Write(p []byte) (int, error) {
	if z.body {
		z.reply = [4]byte{'O', 'K', '\r', '\n'}
		z.rpos = 0
		z.rlen = 4
		z.body = false
	} else {
		z.body = true
	}
	return len(p), nil
}

func TestATTransportWriteAndZeroAllocs(t *testing.T) {
	f := &fakeATBridge{}
	tr := newTestATTransport(f)

	// Zero-length write is a no-op and sends nothing to the bridge.
	if n, err := tr.Write(nil); err != nil || n != 0 {
		t.Fatalf("Write(nil) = %d, %v; want 0, nil", n, err)
	}
	if len(f.cmds) != 0 {
		t.Fatalf("Write(nil) sent commands: %v", f.cmds)
	}

	pkt := []byte{PacketCommand, 0x03, 0x0C, 0x00}
	n, err := tr.Write(pkt)
	if err != nil || n != len(pkt) {
		t.Fatalf("Write = %d, %v; want %d, nil", n, err, len(pkt))
	}
	if len(f.hciOut) != 1 || !bytes.Equal(f.hciOut[0], pkt) {
		t.Fatalf("bridge received %x, want %x", f.hciOut, pkt)
	}

	f.writeErr = true
	if _, err := tr.Write(pkt); !errors.Is(err, errATError) {
		t.Fatalf("Write on bridge ERROR = %v, want %v", err, errATError)
	}

	// Verify steady-state Write does not allocate.
	z := &zeroAllocATSerial{}
	ztr := NewATTransport(z)
	allocs := testing.AllocsPerRun(50, func() {
		if _, err := ztr.Write(pkt); err != nil {
			t.Fatalf("Write failed: %v", err)
		}
	})
	if allocs != 0 {
		t.Fatalf("Write allocated %.1f times per run, want 0", allocs)
	}
}

func TestATTransportConcurrentPollAndWrite(t *testing.T) {
	f := &fakeATBridge{
		onHCIWrite: func(pkt []byte) []byte {
			if len(pkt) >= 4 && pkt[0] == PacketCommand {
				opcode := binary.LittleEndian.Uint16(pkt[1:3])
				return commandComplete(opcode, 0)
			}
			return nil
		},
	}
	tr := newTestATTransport(f)
	if err := tr.Open(); err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	stack := NewStack(tr)
	stack.HCI.commandTimeout = time.Second

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				if err := stack.HCI.Poll(); err != nil {
					t.Errorf("Poll error: %v", err)
					return
				}
				time.Sleep(time.Millisecond)
			}
		}
	}()

	for i := 0; i < 20; i++ {
		if err := stack.HCI.Reset(); err != nil {
			close(done)
			wg.Wait()
			t.Fatalf("Reset %d failed: %v", i, err)
		}
	}

	close(done)
	wg.Wait()

	if f.interleaved {
		t.Fatal("AT commands were interleaved on serial port")
	}
}

// endlessATSerial always has a byte ready.
type endlessATSerial struct{ reads int }

func (e *endlessATSerial) Buffered() int { return 1 }

func (e *endlessATSerial) ReadByte() (byte, error) {
	e.reads++
	return 'x', nil
}

func (e *endlessATSerial) Write(p []byte) (int, error) { return len(p), nil }

func TestATTransportFlushInputBounded(t *testing.T) {
	e := &endlessATSerial{}
	tr := NewATTransport(e)
	tr.flushInput()
	if e.reads != atFlushLimit {
		t.Fatalf("flushInput read %d bytes, want %d", e.reads, atFlushLimit)
	}
}
