//go:build linux && !baremetal

package bluez

import (
	"errors"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"tinygo.org/x/bluetooth/classic"
)

var (
	// ErrClosed is returned when the channel is closed.
	ErrClosed = errors.New("bluez: channel closed")
	// ErrTimeout is returned when Read gets no packet in time.
	ErrTimeout = errors.New("bluez: no packet in time")
	// ErrTooBig is returned for a packet over the MTU of the other side.
	ErrTooBig = errors.New("bluez: packet bigger than the channel takes")
)

// Socket options from include/net/bluetooth/bluetooth.h and l2cap.h in Linux.
const (
	btSecurity       = 4
	btSecurityLow    = 1
	btSecurityMedium = 2
	l2capOptions     = 0x01
)

// l2capOpts is struct l2cap_options in include/net/bluetooth/l2cap.h.
type l2capOpts struct {
	omtu, imtu, flushTo   uint16
	mode, fcs, maxTx, pad uint8
	txwinSize             uint16
}

// Channel is an L2CAP channel on a kernel socket.
type Channel struct {
	PSM uint16
	// RemoteMTU is the largest packet the other side takes.
	RemoteMTU int

	addr   classic.Addr
	f      *os.File
	mtu    int
	once   sync.Once
	closed chan struct{}
}

// Addr is the address of the other side.
func (ch *Channel) Addr() classic.Addr { return ch.addr }

// Closed is closed once the channel closes.
func (ch *Channel) Closed() <-chan struct{} { return ch.closed }

// Read waits up to d (0: forever) for the next packet.
func (ch *Channel) Read(d time.Duration) ([]byte, error) {
	var deadline time.Time
	if d > 0 {
		deadline = time.Now().Add(d)
	}
	if err := ch.f.SetReadDeadline(deadline); err != nil {
		return nil, ErrClosed
	}
	buf := make([]byte, ch.mtu)
	n, err := ch.f.Read(buf)
	switch {
	case err == nil:
		return buf[:n], nil
	case errors.Is(err, os.ErrDeadlineExceeded):
		return nil, ErrTimeout
	}
	ch.Close()
	return nil, ErrClosed
}

// Send sends one packet.
func (ch *Channel) Send(p []byte) error {
	if len(p) > ch.RemoteMTU {
		return ErrTooBig
	}
	if _, err := ch.f.Write(p); err != nil {
		select {
		case <-ch.closed:
			return ErrClosed
		default:
		}
		return err
	}
	return nil
}

// Close closes the channel.
func (ch *Channel) Close() error {
	var err error
	ch.once.Do(func() {
		err = ch.f.Close()
		close(ch.closed)
	})
	return err
}

// socket makes a nonblocking L2CAP socket with our MTU and security.
func (h *Host) socket() (*os.File, syscall.RawConn, error) {
	fd, err := unix.Socket(unix.AF_BLUETOOTH, unix.SOCK_SEQPACKET|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, unix.BTPROTO_L2CAP)
	if err != nil {
		return nil, nil, err
	}
	if err := h.setOptions(fd); err != nil {
		unix.Close(fd)
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), "l2cap")
	rc, err := f.SyscallConn()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return f, rc, nil
}

func (h *Host) setOptions(fd int) error {
	if h.MTU > 0 {
		o, err := getOpts(fd)
		if err != nil {
			return err
		}
		o.imtu = uint16(min(h.MTU, 0xffff))
		if err := setsockopt(fd, unix.SOL_L2CAP, l2capOptions, unsafe.Pointer(&o), unsafe.Sizeof(o)); err != nil {
			return err
		}
	}
	// struct bt_security is the level and the key size.
	sec := [2]byte{btSecurityLow, 0}
	if h.Secure {
		sec[0] = btSecurityMedium
	}
	return setsockopt(fd, unix.SOL_BLUETOOTH, btSecurity, unsafe.Pointer(&sec), 2)
}

// newChannel takes over the connected socket f.
func newChannel(f *os.File, rc syscall.RawConn, psm uint16, a classic.Addr) (*Channel, error) {
	var o l2capOpts
	var oerr error
	if err := rc.Control(func(fd uintptr) { o, oerr = getOpts(int(fd)) }); err != nil {
		oerr = err
	}
	if oerr != nil {
		f.Close()
		return nil, oerr
	}
	return &Channel{
		PSM:       psm,
		RemoteMTU: int(o.omtu),
		addr:      a,
		f:         f,
		mtu:       int(o.imtu),
		closed:    make(chan struct{}),
	}, nil
}

// Dial opens an L2CAP channel to psm on the device at a. The kernel connects
// to the device first if needed. With Secure set the link is encrypted, which
// pairs the device if it is not paired yet.
func (h *Host) Dial(a classic.Addr, psm uint16) (*Channel, error) {
	f, rc, err := h.socket()
	if err != nil {
		return nil, err
	}
	sa := sockaddr(a, psm)
	var cerr error
	if err := rc.Control(func(fd uintptr) { cerr = unix.Connect(int(fd), sa) }); err != nil {
		cerr = err
	}
	if cerr == unix.EINPROGRESS {
		// The socket turns writable when the connect ends.
		waited := false
		err := rc.Write(func(fd uintptr) bool {
			if !waited {
				waited = true
				return false
			}
			n, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_ERROR)
			if cerr = err; err == nil && n != 0 {
				cerr = syscall.Errno(n)
			}
			return true
		})
		if err != nil {
			cerr = err
		}
	}
	if cerr != nil {
		f.Close()
		return nil, cerr
	}
	return newChannel(f, rc, psm, a)
}

// sockaddr is the address to connect to. x/sys reverses Addr on connect, but
// not on accept.
func sockaddr(a classic.Addr, psm uint16) *unix.SockaddrL2 {
	sa := &unix.SockaddrL2{PSM: psm, AddrType: unix.BDADDR_BREDR}
	for i := range a {
		sa.Addr[i] = a[5-i]
	}
	return sa
}

// Listener takes L2CAP channels on one PSM.
type Listener struct {
	f *os.File
}

// Close stops the listener. Channels it took stay open.
func (l *Listener) Close() error { return l.f.Close() }

// ErrPSMInUse is returned by Listen when another program, such as the a2dp or
// avrcp plugin of bluetoothd, holds the PSM.
var ErrPSMInUse = errors.New("bluez: PSM in use by another program")

// Listen takes L2CAP channels on psm and hands each one to accept in a new
// goroutine. A PSM is odd. Below 0x1001 it needs CAP_NET_BIND_SERVICE. The
// kernel takes a channel only on an encrypted link, unless the other side has
// no secure simple pairing. See Core v5.4 Vol 3 Part C section 5.2.2.
func (h *Host) Listen(psm uint16, accept func(*Channel)) (*Listener, error) {
	f, rc, err := h.socket()
	if err != nil {
		return nil, err
	}
	if cerr := rc.Control(func(fd uintptr) {
		err = unix.Bind(int(fd), &unix.SockaddrL2{PSM: psm, AddrType: unix.BDADDR_BREDR})
		if err == nil {
			err = unix.Listen(int(fd), 4)
		}
	}); cerr != nil {
		err = cerr
	}
	if err != nil {
		f.Close()
		switch err {
		case unix.EADDRINUSE:
			return nil, ErrPSMInUse
		case unix.EACCES:
			return nil, errors.New("bluez: PSM 0x" + strconv.FormatUint(uint64(psm), 16) + " needs CAP_NET_BIND_SERVICE")
		}
		return nil, err
	}
	l := &Listener{f: f}
	go l.run(rc, psm, accept)
	return l, nil
}

func (l *Listener) run(rc syscall.RawConn, psm uint16, accept func(*Channel)) {
	for {
		var nfd int
		var sa unix.Sockaddr
		var aerr error
		err := rc.Read(func(fd uintptr) bool {
			nfd, sa, aerr = unix.Accept4(int(fd), unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC)
			return aerr != unix.EAGAIN
		})
		if err != nil {
			return // closed
		}
		if aerr != nil {
			if aerr == unix.ECONNABORTED || aerr == unix.EINTR {
				continue
			}
			return
		}
		var a classic.Addr
		if l2, ok := sa.(*unix.SockaddrL2); ok {
			a = classic.Addr(l2.Addr)
		}
		f := os.NewFile(uintptr(nfd), "l2cap")
		crc, err := f.SyscallConn()
		if err != nil {
			f.Close()
			continue
		}
		ch, err := newChannel(f, crc, psm, a)
		if err != nil {
			continue
		}
		go accept(ch)
	}
}

func getOpts(fd int) (l2capOpts, error) {
	var o l2capOpts
	n := uint32(unsafe.Sizeof(o))
	_, _, e := unix.Syscall6(unix.SYS_GETSOCKOPT, uintptr(fd), unix.SOL_L2CAP, l2capOptions, uintptr(unsafe.Pointer(&o)), uintptr(unsafe.Pointer(&n)), 0)
	if e != 0 {
		return o, e
	}
	return o, nil
}

func setsockopt(fd, level, name int, p unsafe.Pointer, n uintptr) error {
	_, _, e := unix.Syscall6(unix.SYS_SETSOCKOPT, uintptr(fd), uintptr(level), uintptr(name), uintptr(p), n, 0)
	if e != 0 {
		return e
	}
	return nil
}
