package hci

import (
	"bytes"
	"sync"
	"testing"
	"time"
)

// connComplete is an LE Connection Complete event.
func connComplete(status uint8, handle uint16, role uint8) []byte {
	return leEvent(LEMetaConnComplete, status, byte(handle), byte(handle>>8), role,
		0x00, 6, 5, 4, 3, 2, 1, 0x18, 0x00, 0x00, 0x00, 0xc8, 0x00, 0x00)
}

func advReport() []byte {
	return leEvent(LEMetaAdvertisingReport, 1, 0x00, 0x01, 6, 5, 4, 3, 2, 1, 3, 0x02, 0x01, 0x06, 0xc5)
}

func TestPollDrainsEveryPacket(t *testing.T) {
	s, _, err := pollOnce(t,
		advReport(),
		event(EventDisconnComplete, 0x00, 0x40, 0x00, ReasonRemoteUserTerminated),
		advReport(),
	)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if s.HCI.advLen != 2 {
		t.Errorf("queued %d reports; want 2", s.HCI.advLen)
	}
	if s.HCI.connEventLen != 1 {
		t.Errorf("queued %d connection events; want 1", s.HCI.connEventLen)
	}
}

func TestConnectionEventsKeepTheirOrder(t *testing.T) {
	s, _, err := pollOnce(t,
		connComplete(0, 0x0040, 0x01),
		connComplete(0, 0x0041, 0x00),
		event(EventDisconnComplete, 0x00, 0x40, 0x00, ReasonRemoteUserTerminated),
	)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}

	want := []struct {
		handle       uint16
		disconnected bool
	}{{0x0040, false}, {0x0041, false}, {0x0040, true}}
	for i, w := range want {
		ev, ok := s.HCI.NextConnectionEvent()
		if !ok {
			t.Fatalf("event %d missing", i)
		}
		if ev.Handle != w.handle || ev.Disconnected != w.disconnected {
			t.Errorf("event %d = handle %#x disconnected %v; want %#x %v",
				i, ev.Handle, ev.Disconnected, w.handle, w.disconnected)
		}
	}
	if s.HCI.findConn(0x0040) != nil || s.HCI.findConn(0x0041) == nil {
		t.Error("connection table does not match the events")
	}
}

func TestFailedConnectionIsNotTracked(t *testing.T) {
	// A cancelled LE Create Connection completes with Unknown Connection
	// Identifier.
	s, _, err := pollOnce(t, connComplete(0x02, 0x0000, 0x00))
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}

	ev, ok := s.HCI.NextConnectionEvent()
	if !ok || ev.Status != 0x02 {
		t.Fatalf("NextConnectionEvent = %v, %v; want the failed connection", ev, ok)
	}
	if s.HCI.numConns != 0 {
		t.Error("a failed connection was added to the connection table")
	}
	if _, err := s.ATT.ConnectionData(0x0000); err != ErrATTUnknownConnection {
		t.Error("a failed connection was added to ATT")
	}
}

func TestConnectionPastTheLimitIsDropped(t *testing.T) {
	f := &fakeTransport{rx: [][]byte{connComplete(0, 0x0050, 0x01)}}
	s := newTestStack(f)
	for i := range MaxConnections {
		s.HCI.addConn(uint16(0x40 + i))
	}

	if err := s.HCI.Poll(); err != nil {
		t.Fatalf("Poll: %v", err)
	}

	ev, ok := s.HCI.NextConnectionEvent()
	if !ok || ev.Handle != 0x0050 || ev.Status != StatusConnectionLimitExceeded {
		t.Fatalf("NextConnectionEvent = %v, %v; want a failed connection", ev, ok)
	}
	if _, err := s.ATT.ConnectionData(0x0050); err != ErrATTUnknownConnection {
		t.Error("a connection past the limit was added to ATT")
	}

	want := []byte{PacketCommand, OCFDisconnect, OGFLinkCtl << 2, 3, 0x50, 0x00, ReasonLowResources}
	if len(f.tx) != 1 || !bytes.Equal(f.tx[0], want) {
		t.Errorf("written = %#v; want one Disconnect %#v", f.tx, want)
	}
}

func TestQueuesAreBounded(t *testing.T) {
	f := &fakeTransport{}
	for i := 0; i < advQueueLen+3; i++ {
		f.rx = append(f.rx, advReport())
	}
	for i := 0; i < connEventQueueLen+3; i++ {
		f.rx = append(f.rx, event(EventDisconnComplete, 0x00, byte(i), 0x00, 0x13))
	}

	s := newTestStack(f)
	if err := s.HCI.Poll(); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if s.HCI.advLen != advQueueLen {
		t.Errorf("advLen = %d; want %d", s.HCI.advLen, advQueueLen)
	}

	// The oldest events are kept.
	for i := 0; i < connEventQueueLen; i++ {
		ev, ok := s.HCI.NextConnectionEvent()
		if !ok || ev.Handle != uint16(i) {
			t.Fatalf("event %d = %v, %v; want handle %d", i, ev, ok, i)
		}
	}
	if _, ok := s.HCI.NextConnectionEvent(); ok {
		t.Error("more events than the queue holds")
	}
}

func TestLateCompletionDoesNotReplaceTheResponse(t *testing.T) {
	// A Command Complete for a command sent without waiting arrives first.
	// The waiting command keeps its own status and return parameters.
	opcode := OpCode(OGFInfoParam, OCFReadBDAddr)
	addr := []byte{1, 2, 3, 4, 5, 6}
	f := &fakeTransport{rx: [][]byte{
		commandComplete(OpCode(OGFLECtrl, OCFLESetAdvertiseEnable), 0x0c),
		commandComplete(opcode, 0, addr...),
	}}
	s := newTestStack(f)

	if err := s.HCI.ReadBdAddr(); err != nil {
		t.Fatalf("ReadBdAddr: %v", err)
	}
	if s.HCI.CommandStatus() != 0 {
		t.Errorf("CommandStatus = %#x; want 0", s.HCI.CommandStatus())
	}
	if got := s.HCI.Address().MAC; !bytes.Equal(got[:], addr) {
		t.Errorf("Address = %v; want %v", got, addr)
	}
}

func TestSendFromAHandlerWhileBuffersAreFull(t *testing.T) {
	// The MTU response has to wait for a buffer while Poll is handling the
	// request. The completion behind the request frees it.
	s, f := newTestATT(t, attPacket(OpMTUReq, 0x40, 0x00), numCompleted(testConnHandle, 1))
	s.HCI.setBufferSize(27, 1)
	s.HCI.pendingPkt = 1

	if err := s.HCI.Poll(); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if got := sentPDU(t, f, 0); got[0] != OpMTUResponse {
		t.Errorf("response opcode = %#x; want OpMTUResponse", got[0])
	}
	if s.HCI.end != 0 {
		t.Errorf("%d bytes left in the read buffer; want 0", s.HCI.end)
	}
}

// lockedTransport makes the fake transport safe for a test with goroutines.
type lockedTransport struct {
	mu sync.Mutex
	f  *fakeTransport
}

func (l *lockedTransport) StartRead() { l.mu.Lock(); l.f.StartRead(); l.mu.Unlock() }
func (l *lockedTransport) EndRead()   { l.mu.Lock(); l.f.EndRead(); l.mu.Unlock() }
func (l *lockedTransport) Buffered() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Buffered()
}
func (l *lockedTransport) Read(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Read(b)
}
func (l *lockedTransport) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.f.Write(b)
}

func TestCommandsAndSendsWhileAnotherGoroutinePolls(t *testing.T) {
	opcode := OpCode(OGFHostCtl, OCFReset)
	f := &fakeTransport{}
	lt := &lockedTransport{f: f}

	s := NewStack(lt)
	s.HCI.commandTimeout = time.Second
	s.HCI.responseTimeout = time.Second
	s.HCI.setBufferSize(27, 1)
	s.HCI.addConn(testConnHandle)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = s.HCI.Poll()
			time.Sleep(10 * time.Microsecond)
		}
	}()

	for i := 0; i < 20; i++ {
		lt.mu.Lock()
		f.replies = append(f.replies, commandComplete(opcode, 0))
		lt.mu.Unlock()
		if err := s.HCI.Reset(); err != nil {
			t.Fatalf("Reset %d: %v", i, err)
		}

		// Two fragments with one controller buffer, so the second waits for
		// the completion of the first.
		lt.mu.Lock()
		f.replies = append(f.replies, numCompleted(testConnHandle, 1), numCompleted(testConnHandle, 1))
		lt.mu.Unlock()
		if err := s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(40)); err != nil {
			t.Fatalf("SendACLPacket %d: %v", i, err)
		}
	}

	close(stop)
	wg.Wait()
}

func TestSendWaitingOnAClosedConnectionFails(t *testing.T) {
	s := NewStack(&lockedTransport{f: &fakeTransport{}})
	s.HCI.responseTimeout = time.Second
	s.HCI.setBufferSize(27, 1)
	s.HCI.addConn(testConnHandle)
	s.HCI.conns[0].pending = 1
	s.HCI.pendingPkt = 1

	// The send waits, and the poller removes the connection meanwhile.
	done := make(chan error, 1)
	go func() { done <- s.HCI.SendACLPacket(testConnHandle, CIDATT, testData(1)) }()
	time.Sleep(5 * time.Millisecond)
	s.HCI.removeConn(testConnHandle)

	if err := <-done; err != ErrDisconnected {
		t.Errorf("SendACLPacket = %v; want ErrDisconnected", err)
	}

	s.HCI.mu.Lock()
	defer s.HCI.mu.Unlock()
	if s.HCI.pendingPkt != 0 {
		t.Errorf("pendingPkt = %d; want 0", s.HCI.pendingPkt)
	}
}

// echoController answers each command with a Command Complete for its opcode.
type echoController struct {
	mu  sync.Mutex
	f   fakeTransport
	ret map[uint16][]byte
}

func (c *echoController) StartRead() {}
func (c *echoController) EndRead()   {}
func (c *echoController) Buffered() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.f.Buffered()
}
func (c *echoController) Read(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.f.Read(b)
}
func (c *echoController) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(b) >= 4 && b[0] == PacketCommand {
		opcode := uint16(b[1]) | uint16(b[2])<<8
		c.f.rx = append(c.f.rx, commandComplete(opcode, 0, c.ret[opcode]...))
	}
	return len(b), nil
}

func TestCommandResultsDoNotMix(t *testing.T) {
	addr := []byte{1, 2, 3, 4, 5, 6}
	c := &echoController{ret: map[uint16][]byte{
		OpCode(OGFInfoParam, OCFReadBDAddr):    addr,
		OpCode(OGFLECtrl, OCFLEReadBufferSize): {100, 0, 5},
	}}

	s := NewStack(c)
	s.HCI.commandTimeout = time.Second

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, fn := range []func() error{s.HCI.ReadBdAddr, s.HCI.ReadLEBufferSize} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 500 {
				if err := fn(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("command failed: %v", err)
	}
	if got := s.HCI.Address().MAC; !bytes.Equal(got[:], addr) {
		t.Errorf("Address = %v; want %v", got, addr)
	}
	if got := s.HCI.ACLDataLength(); got != 100 {
		t.Errorf("ACLDataLength = %d; want 100", got)
	}
}

// attController answers each ATT Read Request and serves queued events.
type attController struct {
	mu sync.Mutex
	f  fakeTransport
}

func (c *attController) StartRead() {}
func (c *attController) EndRead()   {}
func (c *attController) Buffered() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.f.Buffered()
}
func (c *attController) Read(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.f.Read(b)
}
func (c *attController) Write(b []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(b) > 9 && b[0] == PacketACLData && b[9] == OpReadReq {
		c.f.rx = append(c.f.rx, attPacket(OpReadResponse, 7))
	}
	return len(b), nil
}
func (c *attController) queue(pkts ...[]byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.f.rx = append(c.f.rx, pkts...)
}

func TestATTRequestsWhileConnectionsChange(t *testing.T) {
	c := &attController{}
	s := NewStack(c)
	s.HCI.responseTimeout = time.Second
	if err := s.ATT.addConnection(testConnHandle); err != nil {
		t.Fatalf("addConnection: %v", err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			c.queue(connComplete(0, 0x0041, 0x01),
				event(EventDisconnComplete, 0x00, 0x41, 0x00, ReasonRemoteUserTerminated))
			_ = s.HCI.Poll()
		}
	}()

	for i := range 200 {
		if err := s.ATT.ReadReq(testConnHandle, 0x0003); err != nil {
			t.Fatalf("ReadReq %d: %v", i, err)
		}
		cd, _ := s.ATT.ConnectionData(testConnHandle)
		if !bytes.Equal(cd.Value, []byte{7}) {
			t.Fatalf("Value %d = %#v; want 7", i, cd.Value)
		}
	}

	close(stop)
	wg.Wait()
}

func TestConnectionEventsDoNotChangeAdvertising(t *testing.T) {
	// Only the caller knows if it wants to advertise.
	_, f, err := pollOnce(t,
		connComplete(0, 0x0040, 0x00),
		connComplete(0, 0x0041, 0x01),
		event(EventDisconnComplete, 0x00, 0x40, 0x00, ReasonRemoteUserTerminated),
		event(EventDisconnComplete, 0x00, 0x41, 0x00, ReasonRemoteUserTerminated),
	)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}

	enable := []byte{PacketCommand, 0x0a, 0x20}
	for _, pkt := range f.tx {
		if bytes.HasPrefix(pkt, enable) {
			t.Errorf("sent LE Set Advertise Enable % x", pkt)
		}
	}
}
