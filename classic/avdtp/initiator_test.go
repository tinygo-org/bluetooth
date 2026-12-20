// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

// fake answers a command with a message type and parameters.
// Type 0xFF sends the parameters as the packet, after the command's label.
type fake func(signal byte, p []byte) (typ byte, out []byte)

// newFake connects an agent with end point local to a peer that answers with f.
func newFake(t *testing.T, local *Endpoint, f fake) *Session {
	t.Helper()
	air := sim.NewAir()
	a := newPeer(t, air, addrA, func(m *l2cap.Mux) *Agent { return New(m, local) })
	b := newPeer(t, air, addrB, func(m *l2cap.Mux) *Agent {
		m.Listen(l2cap.PSMAVDTP, func(ch *l2cap.Channel) {
			for {
				p, err := ch.Read(0)
				if err != nil {
					return
				}
				if len(p) < 2 || p[0]&3 != msgCommand {
					continue
				}
				typ, out := f(p[1]&0x3F, p[2:])
				if typ == 0xFF {
					_ = ch.Send(append([]byte{p[0]&0xF0 | out[0]}, out[1:]...))
					continue
				}
				_ = ch.Send(append([]byte{p[0]&0xF0 | typ, p[1]}, out...))
			}
		})
		return nil
	})
	s, err := a.a.Connect(a.connect(t, b))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAnswers(t *testing.T) {
	var last []byte
	old := Debug
	Debug = func(s string) { last = []byte(s) }
	t.Cleanup(func() { Debug = old })

	s := newFake(t, &Endpoint{SEID: 1, Caps: sbcCaps(false)}, func(signal byte, p []byte) (byte, []byte) {
		switch signal {
		case sigDiscover:
			return msgGeneralReject, nil
		case sigGetAllCaps:
			return msgReject, nil
		case sigGetCaps:
			return msgAccept, sbcCaps(false).bytes(false)
		case sigOpen:
			return msgReject, []byte{errBadState}
		case sigSetConfig:
			return msgReject, []byte{catMediaCodec, errUnsupportedCfg}
		case sigDelayReport:
			// An answer to another signal.
			return 0xFF, []byte{msgAccept, sigOpen}
		}
		return msgReject, []byte{0x42}
	})
	if _, err := s.Discover(); err != Error(0x19) {
		t.Fatalf("general reject: %v", err)
	}

	// Pre 1.3 devices reject Get All Capabilities (AVDTP v1.3 section 8.8).
	caps, ok, err := s.Capabilities(1)
	if err != nil || !ok || caps.SBC != AllSBC {
		t.Fatalf("Capabilities %+v %v %v", caps, ok, err)
	}
	if last == nil || !strings.Contains(string(last), "refusal of signal 0x0c") {
		t.Fatalf("Debug %q", last)
	}

	if _, err := s.request(nil, sigDelayReport, 1<<2, 0, 0); err != errBadMsg {
		t.Fatalf("wrong signal: %v", err)
	}
	if _, err := s.request(nil, sigGetConfig, 1<<2); err != Error(0x42) {
		t.Fatalf("reject: %v", err)
	}
}

func TestConfigureRejected(t *testing.T) {
	ep := &Endpoint{SEID: 1, Caps: sbcCaps(false)}
	var openOK atomic.Bool
	s := newFake(t, ep, func(signal byte, p []byte) (byte, []byte) {
		switch signal {
		case sigSetConfig:
			if p[0]>>2 == 9 {
				return msgReject, []byte{catMediaCodec, errUnsupportedCfg}
			}
			return msgAccept, nil
		case sigOpen:
			if !openOK.Load() {
				return msgReject, []byte{errBadState}
			}
		}
		return msgAccept, nil
	})
	cfg, _ := Choose(AllSBC, 53)
	if _, err := s.Configure(ep, 9, cfg, false); err != Error(errUnsupportedCfg) {
		t.Fatalf("SetConfig rejected: %v", err)
	}
	if s.Stream() != nil {
		t.Fatal("stream kept")
	}
	if _, err := s.Configure(ep, 1, cfg, false); err != Error(errBadState) {
		t.Fatalf("Open rejected: %v", err)
	}
	if s.Stream() != nil {
		t.Fatal("stream kept")
	}
	openOK.Store(true)
	st, err := s.Configure(ep, 1, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.WaitOpen(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStreamRejected(t *testing.T) {
	ep := &Endpoint{SEID: 1, Caps: sbcCaps(false)}
	s := newFake(t, ep, func(signal byte, p []byte) (byte, []byte) {
		switch signal {
		case sigSuspend:
			return msgReject, []byte{p[0], errBadState}
		case sigClose:
			return msgReject, []byte{errBadState}
		}
		return msgAccept, nil
	})
	cfg, _ := Choose(AllSBC, 53)
	st, err := s.Configure(ep, 1, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	if err := st.Suspend(); err != Error(errBadState) {
		t.Fatalf("Suspend: %v", err)
	}
	if !st.Streaming() {
		t.Fatal("not streaming")
	}
	if err := st.Close(); err != Error(errBadState) {
		t.Fatalf("Close: %v", err)
	}
	waitDone(t, st.Done())
}

func TestStartRejected(t *testing.T) {
	ep := &Endpoint{SEID: 1, Caps: sbcCaps(false)}
	s := newFake(t, ep, func(signal byte, p []byte) (byte, []byte) {
		if signal == sigStart {
			return msgReject, []byte{p[0], errSEPInUse}
		}
		return msgAccept, nil
	})
	cfg, _ := Choose(AllSBC, 53)
	st, err := s.Configure(ep, 1, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != Error(errSEPInUse) {
		t.Fatalf("Start: %v", err)
	}
	if st.Streaming() {
		t.Fatal("streaming")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, st.Done())
}

// Capabilities falls back to Get Capabilities on an old agent.
func TestOldAgent(t *testing.T) {
	air := sim.NewAir()
	a := newPeer(t, air, addrA, func(m *l2cap.Mux) *Agent { return New(m) })
	b := newPeer(t, air, addrB, func(m *l2cap.Mux) *Agent {
		g := New(m, &Endpoint{SEID: 1, Sink: true, Caps: sbcCaps(true)})
		g.Old = true
		return g
	})
	s, err := a.a.Connect(a.connect(t, b))
	if err != nil {
		t.Fatal(err)
	}
	caps, ok, err := s.Capabilities(1)
	if err != nil || !ok || caps.SBC != AllSBC || caps.DelayReporting {
		t.Fatalf("caps %+v %v %v", caps, ok, err)
	}
	if _, _, err := s.Capabilities(5); err != Error(errBadACPSEID) {
		t.Fatalf("bad SEID: %v", err)
	}
}

func TestErrorText(t *testing.T) {
	for e, want := range map[Error]string{
		errSEPInUse:       "busy",
		errUnsupportedCfg: "settings",
		errBadState:       "not now",
		0x19:              "error 0x19",
	} {
		if !strings.Contains(e.Error(), want) {
			t.Errorf("%#x: %q", byte(e), e.Error())
		}
	}
}

func TestSBCBytes(t *testing.T) {
	c := SBC{Freq48000, ModeDual, Blocks8, Subbands4, AllocSNR, 10, 40}
	if got := ParseSBC(c.Bytes()); got != c {
		t.Fatalf("got %+v", got)
	}
}

func TestSetOffered(t *testing.T) {
	e := &Endpoint{SEID: 1}
	e.SetOffered(false)
	if !e.off {
		t.Fatal("still offered")
	}
	e.SetOffered(true)
	if e.off {
		t.Fatal("not offered")
	}
}
