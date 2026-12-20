// SPDX-License-Identifier: BSD-3-Clause

package avrcp

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

// connect starts two hosts on one air and connects the first to the second.
// It returns the first host's link.
func connect(t *testing.T, phone, spk func(*l2cap.Mux)) *l2cap.Link {
	t.Helper()
	air := sim.NewAir()
	var pm *l2cap.Mux
	ph := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 6}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = l2cap.New(h)
		phone(pm)
	})
	sh := simhost.New(t, air.Controller(classic.Addr{6, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		spk(l2cap.New(h))
		h.Discoverable = true
	})
	c, err := ph.Connect(sh.Addr())
	if err != nil {
		t.Fatal(err)
	}
	return pm.Link(c)
}

// agents connects two agents and opens a session from the first.
func agents(t *testing.T, setup func(spk *Agent)) (*Agent, *Agent, *Session) {
	t.Helper()
	var phone, spk *Agent
	l := connect(t, func(m *l2cap.Mux) { phone = New(m) }, func(m *l2cap.Mux) {
		spk = New(m)
		if setup != nil {
			setup(spk)
		}
	})
	s, err := phone.Connect(l)
	if err != nil {
		t.Fatal(err)
	}
	return phone, spk, s
}

func recv[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timeout")
	}
	var z T
	return z
}

func TestButtonString(t *testing.T) {
	for b, want := range map[Button]string{
		VolumeUp: "volume up", VolumeDown: "volume down", Mute: "mute",
		Play: "play", Stop: "stop", Pause: "pause", Next: "next",
		Previous: "previous", 0x01: "button",
	} {
		if got := b.String(); got != want {
			t.Errorf("%#x: got %q, want %q", byte(b), got, want)
		}
	}
}

type press struct {
	b       Button
	pressed bool
}

func TestPress(t *testing.T) {
	presses := make(chan press, 4)
	sessions := make(chan *Session, 1)
	_, _, s := agents(t, func(spk *Agent) {
		spk.OnButton = func(_ *Session, b Button, pressed bool) { presses <- press{b, pressed} }
		spk.OnSession = func(s *Session) { sessions <- s }
	})
	if err := s.Press(Play); err != nil {
		t.Fatal(err)
	}
	got := map[press]bool{recv(t, presses): true, recv(t, presses): true}
	if !got[press{Play, true}] || !got[press{Play, false}] {
		t.Fatalf("got %v", got)
	}
	theirs := recv(t, sessions)
	if theirs.Link() == nil {
		t.Fatal("no link")
	}
	if theirs.SetsVolume() {
		t.Fatal("sets volume before any SetVolume")
	}
}

func TestPressNotImplemented(t *testing.T) {
	_, _, s := agents(t, nil)
	if err := s.Press(Pause); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("got %v, want ErrNotImplemented", err)
	}
}

func TestEvents(t *testing.T) {
	_, _, s := agents(t, func(spk *Agent) { spk.OnSetVolume = func(byte) {} })
	ev, err := s.Events()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(ev, []byte{EventVolumeChanged}) {
		t.Fatalf("events %x", ev)
	}
	if !s.HasVolume() {
		t.Fatal("no volume")
	}
}

func TestNoVolume(t *testing.T) {
	_, _, s := agents(t, nil)
	ev, err := s.Events()
	if err != nil || len(ev) != 0 {
		t.Fatalf("events %x, %v", ev, err)
	}
	if s.HasVolume() {
		t.Fatal("has volume")
	}
	if _, err := s.SetVolume(10); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("SetVolume: %v, want ErrNotImplemented", err)
	}
	if _, err := s.WatchVolume(); !errors.Is(err, ErrRejected) {
		t.Fatalf("WatchVolume: %v, want ErrRejected", err)
	}
	if s.watchLabel != -1 {
		t.Fatalf("watch label %d after reject", s.watchLabel)
	}
}

func TestSetVolumeMax(t *testing.T) {
	sessions := make(chan *Session, 1)
	_, spk, s := agents(t, func(spk *Agent) {
		spk.QuickSetVolume = true
		spk.OnSetVolume = func(byte) {}
		spk.OnSession = func(s *Session) { sessions <- s }
	})
	v, err := s.SetVolume(200)
	if err != nil {
		t.Fatal(err)
	}
	if v != MaxVolume || spk.Volume() != MaxVolume {
		t.Fatalf("volume %d, agent %d, want %d", v, spk.Volume(), MaxVolume)
	}
	if !recv(t, sessions).SetsVolume() {
		t.Fatal("SetsVolume is false after SetVolume")
	}
}

// A registration is answered with INTERIM and one CHANGED, then the
// controller registers again (AVRCP v1.6 section 6.7.2).
func TestWatchVolume(t *testing.T) {
	phone, spk, s := agents(t, func(spk *Agent) { spk.OnSetVolume = func(byte) {} })
	vols := make(chan byte, 8)
	phone.OnVolume = func(_ *Session, v byte) { vols <- v }
	spk.SetVolume(30)
	v, err := s.WatchVolume()
	if err != nil {
		t.Fatal(err)
	}
	if v != 30 {
		t.Fatalf("volume %d, want 30", v)
	}
	spk.SetVolume(50)
	if v := recv(t, vols); v != 50 {
		t.Fatalf("volume %d, want 50", v)
	}
	// The next change is told whether it comes before or after the new registration.
	spk.SetVolume(200)
	if v := recv(t, vols); v != MaxVolume {
		t.Fatalf("volume %d, want %d", v, MaxVolume)
	}
}

func TestCloseSession(t *testing.T) {
	var phone *Agent
	l := connect(t, func(m *l2cap.Mux) { phone = New(m) }, func(m *l2cap.Mux) { New(m) })
	s, err := phone.Connect(l)
	if err != nil {
		t.Fatal(err)
	}
	if s2, err := phone.Connect(l); err != nil || s2 != s {
		t.Fatalf("second Connect: %p %v, want %p", s2, err, s)
	}
	if phone.Session(l) != s || s.Link() != l {
		t.Fatal("session not found by link")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	recv(t, s.Done())
	if phone.Session(l) != nil {
		t.Fatal("session still listed")
	}
	if err := s.Press(Play); err == nil {
		t.Fatal("Press after close")
	}
}

// The target keeps one control channel per link and closes a second one.
func TestSecondChannelClosed(t *testing.T) {
	var phone *Agent
	l := connect(t, func(m *l2cap.Mux) { phone = New(m) }, func(m *l2cap.Mux) { New(m) })
	if _, err := phone.Connect(l); err != nil {
		t.Fatal(err)
	}
	ch, err := l.Open(PSM)
	if err != nil {
		t.Fatal(err)
	}
	recv(t, ch.Closed())
}

// The session ends when the other device closes the channel.
func TestPeerCloses(t *testing.T) {
	var phone *Agent
	sessions := make(chan *Session, 1)
	l := connect(t, func(m *l2cap.Mux) { phone = New(m) }, func(m *l2cap.Mux) {
		New(m).OnSession = func(s *Session) { sessions <- s }
	})
	s, err := phone.Connect(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := recv(t, sessions).Close(); err != nil {
		t.Fatal(err)
	}
	recv(t, s.Done())
}

// A pending request ends with ErrClosed when the session ends.
func TestRequestClosed(t *testing.T) {
	var phone *Agent
	l := connect(t, func(m *l2cap.Mux) { phone = New(m) }, func(m *l2cap.Mux) {
		m.Listen(PSM, func(ch *l2cap.Channel) {
			if _, err := ch.Read(time.Second); err == nil {
				ch.Close()
			}
		})
	})
	s, err := phone.Connect(l)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Press(Play); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v, want ErrClosed", err)
	}
}

func TestDrop(t *testing.T) {
	s := &Session{watchLabel: -1}
	c := s.calls.Add(2)
	s.drop(2, c)
	if s.calls.At(2) != nil {
		t.Fatal("call still at label")
	}
	if s.calls.Add(2) != c {
		t.Fatal("call not freed")
	}
	// Taken by response. An answer may still come, so it is not freed.
	s.calls.Take(2)
	s.drop(2, c)
	if s.calls.Add(2) == c {
		t.Fatal("taken call freed")
	}
}
