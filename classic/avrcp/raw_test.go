// SPDX-License-Identifier: BSD-3-Clause

package avrcp

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic/l2cap"
)

func cmd(label, ctype, op byte, operands ...byte) []byte {
	return append([]byte{label << 4, pidAVRCP >> 8, pidAVRCP & 0xFF, ctype, panel, op}, operands...)
}

func vendor(label, ctype, pdu byte, params ...byte) []byte {
	return cmd(label, ctype, opVendor, append([]byte{btSIG[0], btSIG[1], btSIG[2], pdu, 0, 0, byte(len(params))}, params...)...)
}

func answer(cmd []byte, rs byte, operands ...byte) []byte {
	return append([]byte{cmd[0] | 0x02, cmd[1], cmd[2], rs, cmd[4], cmd[5]}, operands...)
}

func vendorAnswer(cmd []byte, rs byte, params ...byte) []byte {
	return answer(cmd, rs, append([]byte{btSIG[0], btSIG[1], btSIG[2], cmd[9], 0, 0, byte(len(params))}, params...)...)
}

// rawTarget connects a raw channel from a host with no Agent to a target agent.
func rawTarget(t *testing.T, setup func(*Agent)) *l2cap.Channel {
	t.Helper()
	l := connect(t, func(*l2cap.Mux) {}, func(m *l2cap.Mux) {
		a := New(m)
		if setup != nil {
			setup(a)
		}
	})
	ch, err := l.Open(PSM)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func roundTrip(t *testing.T, ch *l2cap.Channel, p []byte) []byte {
	t.Helper()
	if err := ch.Send(p); err != nil {
		t.Fatal(err)
	}
	r, err := ch.Read(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte(nil), r...)
}

func TestTargetCommands(t *testing.T) {
	ch := rawTarget(t, func(a *Agent) { a.OnSetVolume = func(byte) {} })
	unit := cmd(1, ctStatus, opUnitInfo, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	sub := cmd(2, ctStatus, opSubunitInfo, 0x07, 0xFF, 0xFF, 0xFF, 0xFF)
	badCompany := cmd(5, ctStatus, opVendor, 1, 2, 3, pduGetCapabilities, 0, 0, 1, 0x03)
	for _, tc := range []struct {
		name string
		cmd  []byte
		want []byte
	}{
		{"unit info", unit, answer(unit, rsStable, 0x07, panel, 0xFF, 0xFF, 0xFF)},
		{"subunit info", sub, answer(sub, rsStable, 0x07, panel, 0xFF, 0xFF, 0xFF)},
		{"unknown opcode", cmd(3, ctControl, 0x55, 1, 2), answer(cmd(3, ctControl, 0x55), rsNotImpl, 1, 2)},
		{"short pass through", cmd(4, ctControl, opPassThrough, 0x44), answer(cmd(4, ctControl, opPassThrough), rsNotImpl, 0x44)},
		{"other company", badCompany, answer(badCompany, rsNotImpl, badCompany[6:]...)},
		{"capabilities no params", vendor(6, ctStatus, pduGetCapabilities), vendorAnswer(vendor(6, 0, pduGetCapabilities), rsRejected, 0x01)},
		{"company IDs", vendor(7, ctStatus, pduGetCapabilities, 0x02), vendorAnswer(vendor(7, 0, pduGetCapabilities), rsStable, 0x02, 1, btSIG[0], btSIG[1], btSIG[2])},
		{"unknown capability", vendor(8, ctStatus, pduGetCapabilities, 0x07), vendorAnswer(vendor(8, 0, pduGetCapabilities), rsRejected, 0x01)},
		{"other event", vendor(9, ctNotify, pduRegisterNotify, 0x01, 0, 0, 0, 0), vendorAnswer(vendor(9, 0, pduRegisterNotify), rsRejected, 0x01)},
		{"volume no params", vendor(10, ctControl, pduSetAbsVolume), vendorAnswer(vendor(10, 0, pduSetAbsVolume), rsNotImpl)},
		{"unknown PDU", vendor(11, ctStatus, 0x20), vendorAnswer(vendor(11, 0, 0x20), rsRejected, 0x00)},
	} {
		if got := roundTrip(t, ch, tc.cmd); !bytes.Equal(got, tc.want) {
			t.Errorf("%s: got %x, want %x", tc.name, got, tc.want)
		}
	}
}

// A command for another profile gets an answer with the IPID bit set (AVCTP v1.4 section 6.1.1).
func TestTargetInvalidProfile(t *testing.T) {
	ch := rawTarget(t, nil)
	got := roundTrip(t, ch, []byte{3 << 4, 0x11, 0x0F, ctStatus, panel, opUnitInfo})
	if want := []byte{3<<4 | 0x03, pidAVRCP >> 8, pidAVRCP & 0xFF}; !bytes.Equal(got, want) {
		t.Fatalf("got %x, want %x", got, want)
	}
}

// Packets the target can't use get no answer, so the next answer is for the next command.
func TestTargetIgnores(t *testing.T) {
	ch := rawTarget(t, nil)
	for _, p := range [][]byte{
		{0x02, 0x11, 0x0F, rsStable, panel, opUnitInfo}, // response for another profile
		{0x04, 0x11, 0x0E, ctStatus, panel, opUnitInfo}, // fragmented
		{0x00, 0x11},                 // too short for AVCTP
		{0x00, 0x11, 0x0E, ctStatus}, // too short for AV/C
		{0x52, 0x11, 0x0E, rsStable, panel, opUnitInfo, 0x07}, // answer to no request
	} {
		if err := ch.Send(p); err != nil {
			t.Fatal(err)
		}
	}
	unit := cmd(1, ctStatus, opUnitInfo, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF)
	if got, want := roundTrip(t, ch, unit), answer(unit, rsStable, 0x07, panel, 0xFF, 0xFF, 0xFF); !bytes.Equal(got, want) {
		t.Fatalf("got %x, want %x", got, want)
	}
}

// A device that registers for volume changes is told of the next one only.
func TestTargetVolumeNotify(t *testing.T) {
	agents := make(chan *Agent, 1)
	ch := rawTarget(t, func(a *Agent) {
		a.OnSetVolume = func(byte) {}
		agents <- a
	})
	a := recv(t, agents)
	reg := vendor(4, ctNotify, pduRegisterNotify, EventVolumeChanged, 0, 0, 0, 0)
	if got, want := roundTrip(t, ch, reg), vendorAnswer(reg, rsInterim, EventVolumeChanged, 64); !bytes.Equal(got, want) {
		t.Fatalf("interim: got %x, want %x", got, want)
	}
	a.SetVolume(20)
	r, err := ch.Read(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if want := vendorAnswer(reg, rsChanged, EventVolumeChanged, 20); !bytes.Equal(r, want) {
		t.Fatalf("changed: got %x, want %x", r, want)
	}
	a.SetVolume(30)
	if r, err := ch.Read(100 * time.Millisecond); err == nil {
		t.Fatalf("second change without registration: %x", r)
	}
}

// rawController connects a controller agent to a host that answers each
// command with answer(cmd), or not at all when it returns nil.
func rawController(t *testing.T, reply func(ch *l2cap.Channel, cmd []byte) []byte) *Session {
	t.Helper()
	var phone *Agent
	l := connect(t, func(m *l2cap.Mux) { phone = New(m) }, func(m *l2cap.Mux) {
		m.Listen(PSM, func(ch *l2cap.Channel) {
			for {
				p, err := ch.Read(0)
				if err != nil {
					return
				}
				if r := reply(ch, p); r != nil {
					if ch.Send(r) != nil {
						return
					}
				}
			}
		})
	})
	s, err := phone.Connect(l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestControllerBadAnswers(t *testing.T) {
	s := rawController(t, func(_ *l2cap.Channel, c []byte) []byte {
		if c[5] == opPassThrough {
			return answer(c, rsRejected, c[6:]...)
		}
		switch c[9] {
		case pduGetCapabilities:
			return vendorAnswer(c, rsStable, 0x03, 5, EventVolumeChanged)
		case pduRegisterNotify:
			return vendorAnswer(c, rsInterim, 0x01, 5)
		}
		return vendorAnswer(c, rsAccepted)
	})
	if err := s.Press(Next); !errors.Is(err, ErrRejected) {
		t.Errorf("Press: %v, want ErrRejected", err)
	}
	if _, err := s.Events(); err != errBad {
		t.Errorf("Events: %v, want errBad", err)
	}
	if s.HasVolume() {
		t.Error("HasVolume with a bad answer")
	}
	if _, err := s.SetVolume(5); err != errBad {
		t.Errorf("SetVolume: %v, want errBad", err)
	}
	if _, err := s.WatchVolume(); err != errBad {
		t.Errorf("WatchVolume: %v, want errBad", err)
	}
}

// After a CHANGED the controller registers again, and a volume in the new
// INTERIM that differs from the CHANGED one is told too.
func TestControllerVolumeChanged(t *testing.T) {
	regs := 0
	vols := make(chan byte, 4)
	var s *Session
	s = rawController(t, func(ch *l2cap.Channel, c []byte) []byte {
		if c[5] != opVendor || c[9] != pduRegisterNotify {
			return nil
		}
		regs++
		if regs > 1 {
			return vendorAnswer(c, rsInterim, EventVolumeChanged, 25)
		}
		if err := ch.Send(vendorAnswer(c, rsInterim, EventVolumeChanged, 10)); err != nil {
			return nil
		}
		// A CHANGED for another event is skipped.
		if err := ch.Send(vendorAnswer(c, rsChanged, 0x01, 11)); err != nil {
			return nil
		}
		return vendorAnswer(c, rsChanged, EventVolumeChanged, 20)
	})
	s.a.OnVolume = func(_ *Session, v byte) { vols <- v }
	v, err := s.WatchVolume()
	if err != nil {
		t.Fatal(err)
	}
	if v != 10 {
		t.Fatalf("volume %d, want 10", v)
	}
	if v := recv(t, vols); v != 20 {
		t.Fatalf("volume %d, want 20", v)
	}
	if v := recv(t, vols); v != 25 {
		t.Fatalf("volume %d, want 25", v)
	}
}
