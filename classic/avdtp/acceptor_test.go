// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"bytes"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

// raw sends hand made signaling to an agent.
type raw struct {
	t     *testing.T
	l     *l2cap.Link
	sig   *l2cap.Channel
	label byte
}

func newRaw(t *testing.T, a *peer, rp *peer) *raw {
	t.Helper()
	l := rp.connect(t, a)
	ch, err := l.Open(l2cap.PSMAVDTP)
	if err != nil {
		t.Fatal(err)
	}
	return &raw{t: t, l: l, sig: ch}
}

// cmd sends a command and returns its answer's message type and parameters.
func (r *raw) cmd(signal byte, params ...byte) (byte, []byte) {
	r.t.Helper()
	label := r.label
	r.label = (r.label + 1) & 0x0F
	if err := r.sig.Send(append([]byte{label << 4, signal}, params...)); err != nil {
		r.t.Fatal(err)
	}
	return r.answer(label, signal)
}

func (r *raw) answer(label, signal byte) (byte, []byte) {
	r.t.Helper()
	for {
		p, err := r.sig.Read(time.Second)
		if err != nil {
			r.t.Fatalf("signal 0x%02x: %v", signal, err)
		}
		if p[0]&3 == msgCommand {
			continue
		}
		if p[0]>>4 != label || p[1]&0x3F != signal {
			r.t.Fatalf("answer % x to signal 0x%02x", p, signal)
		}
		return p[0] & 3, append([]byte(nil), p[2:]...)
	}
}

func (r *raw) want(signal byte, params []byte, typ byte, out ...byte) {
	r.t.Helper()
	gt, gp := r.cmd(signal, params...)
	if gt != typ || !bytes.Equal(gp, out) {
		r.t.Fatalf("signal 0x%02x % x: got type %d % x, want type %d % x", signal, params, gt, gp, typ, out)
	}
}

type acpRig struct {
	agent    *peer
	src, aac *Endpoint
	hidden   *Endpoint
	started  chan *Stream
	stopped  chan *Stream
	r        *raw
}

func newAcpRig(t *testing.T, old bool) *acpRig {
	t.Helper()
	air := sim.NewAir()
	g := &acpRig{
		src:     &Endpoint{SEID: 1, Caps: sbcCaps(true)},
		aac:     &Endpoint{SEID: 2, Caps: aacCaps()},
		hidden:  &Endpoint{SEID: 3, Caps: sbcCaps(false)},
		started: make(chan *Stream, 2),
		stopped: make(chan *Stream, 2),
	}
	g.hidden.SetOffered(false)
	g.src.OnStart = func(st *Stream) { g.started <- st }
	g.src.OnStop = func(st *Stream) { g.stopped <- st }
	g.agent = newPeer(t, air, addrA, func(m *l2cap.Mux) *Agent {
		a := New(m, g.src, g.aac, g.hidden)
		a.Old = old
		return a
	})
	rp := newPeer(t, air, addrB, nil)
	g.r = newRaw(t, g.agent, rp)
	return g
}

func (g *acpRig) stream(t *testing.T) *Stream {
	t.Helper()
	var st *Stream
	eventually(t, "no session", func() bool {
		a := g.agent.a
		a.mu.Lock()
		for _, s := range a.sessions {
			st = s.Stream()
		}
		a.mu.Unlock()
		return st != nil
	})
	return st
}

var sbcConfig = []byte{catMediaTransport, 0, catMediaCodec, 6, 0, CodecSBC, Freq44100 | ModeJoint, Blocks16 | Subbands8 | AllocLoudness, 2, 53}

// AVDTP v1.3 section 8.6 to 8.17 give each signal's reject parameters.
func TestAcceptorErrors(t *testing.T) {
	g := newAcpRig(t, false)
	r := g.r

	// Too short to parse, then ignored.
	if err := r.sig.Send([]byte{0}); err != nil {
		t.Fatal(err)
	}
	r.want(sigDiscover, nil, msgAccept, 1<<2, 0, 2<<2, 0)

	r.want(sigGetCaps, nil, msgReject, errBadLength)
	r.want(sigGetCaps, []byte{9 << 2}, msgReject, errBadACPSEID)
	r.want(sigGetCaps, []byte{1 << 2}, msgAccept, sbcCaps(true).bytes(false)...)
	r.want(sigGetAllCaps, []byte{1 << 2}, msgAccept, sbcCaps(true).bytes(true)...)
	r.want(sigGetAllCaps, []byte{2 << 2}, msgAccept, aacCaps().bytes(true)...)

	r.want(sigSetConfig, []byte{1 << 2}, msgReject, 0, errBadLength)
	r.want(sigSetConfig, []byte{9 << 2, 4 << 2}, msgReject, 0, errBadACPSEID)
	r.want(sigSetConfig, []byte{1 << 2, 4 << 2, catMediaCodec, 9, 0}, msgReject, 0, errBadLength)
	r.want(sigSetConfig, []byte{1 << 2, 4 << 2, 0x20, 0}, msgReject, 0, errBadServCat)
	r.want(sigSetConfig, []byte{1 << 2, 4 << 2, catMediaTransport, 0}, msgReject, catMediaCodec, errUnsupportedCfg)
	bad := append([]byte{1 << 2, 4 << 2}, sbcConfig...)
	bad[len(bad)-1] = 60 // bitpool over 53
	r.want(sigSetConfig, bad, msgReject, catMediaCodec, errUnsupportedCfg)
	r.want(sigSetConfig, append([]byte{3 << 2, 4 << 2}, sbcConfig...), msgReject, catMediaCodec, errUnsupportedCfg)

	r.want(sigGetConfig, []byte{1 << 2}, msgReject, errBadState)
	r.want(sigOpen, []byte{1 << 2}, msgReject, errBadState)
	r.want(sigStart, []byte{1 << 2}, msgReject, 1<<2, errBadState)
	r.want(sigSuspend, []byte{1 << 2}, msgReject, 1<<2, errBadState)
	r.want(sigClose, []byte{1 << 2}, msgReject, errBadState)
	r.want(sigAbort, []byte{1 << 2}, msgAccept)
	r.want(sigDelayReport, []byte{1 << 2}, msgReject, errBadLength)
	r.want(sigDelayReport, []byte{1 << 2, 0, 10}, msgAccept)
	r.want(sigReconfigure, []byte{1 << 2}, msgGeneralReject)
	r.want(sigSecurity, []byte{1 << 2}, msgGeneralReject)

	// A fragmented command gets a general reject.
	if err := r.sig.Send([]byte{5<<4 | 1<<2, 2, sigDiscover}); err != nil {
		t.Fatal(err)
	}
	if typ, _ := r.answer(5, sigDiscover); typ != msgGeneralReject {
		t.Fatalf("fragmented: type %d", typ)
	}

	// A media channel before any stream is closed.
	ch, err := r.l.Open(l2cap.PSMAVDTP)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, ch.Closed())
}

func TestAcceptorStream(t *testing.T) {
	g := newAcpRig(t, false)
	r := g.r
	r.want(sigSetConfig, append([]byte{1 << 2, 4 << 2}, append(sbcConfig, catDelayReporting, 0)...), msgAccept)
	st := g.stream(t)
	r.want(sigDiscover, nil, msgAccept, 1<<2|2, 0, 2<<2, 0)
	r.want(sigSetConfig, append([]byte{1 << 2, 4 << 2}, sbcConfig...), msgReject, 0, errSEPInUse)
	aac := append([]byte{catMediaTransport, 0, catMediaCodec, 8, 0, CodecAAC}, AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq44100, Channels: AACStereo, Bitrate: 256000}.Bytes()...)
	r.want(sigSetConfig, append([]byte{2 << 2, 5 << 2}, aac...), msgReject, 0, errSEPInUse)
	r.want(sigGetConfig, []byte{1 << 2}, msgAccept, append(sbcConfig, catDelayReporting, 0)...)
	r.want(sigGetConfig, []byte{2 << 2}, msgReject, errBadState)

	r.want(sigDelayReport, []byte{1 << 2, 0x05, 0xDC}, msgAccept)
	if d, ok := st.Delay(); !ok || d != 150*time.Millisecond {
		t.Fatalf("delay %v %v", d, ok)
	}

	r.want(sigOpen, []byte{1 << 2}, msgAccept)
	r.want(sigOpen, []byte{1 << 2}, msgReject, errBadState)
	media, err := r.l.Open(l2cap.PSMAVDTP)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.WaitOpen(time.Second); err != nil {
		t.Fatal(err)
	}
	if st.MTU() != media.RemoteMTU {
		t.Fatalf("MTU %d, want %d", st.MTU(), media.RemoteMTU)
	}
	// A second media channel is not taken.
	extra, err := r.l.Open(l2cap.PSMAVDTP)
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, extra.Closed())

	r.want(sigStart, []byte{1 << 2}, msgAccept)
	if recv(t, g.started) != st {
		t.Fatal("OnStart stream")
	}
	if err := st.Send([]byte("abc"), 1, 77); err != nil {
		t.Fatal(err)
	}
	p, err := media.Read(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x80, 96, 0, 0, 0, 0, 0, 77, 0, 0, 0, 1, 1, 'a', 'b', 'c'}
	if !bytes.Equal(p, want) {
		t.Fatalf("media % x", p)
	}
	r.want(sigStart, []byte{1 << 2}, msgReject, 1<<2, errBadState)
	r.want(sigSuspend, []byte{1 << 2}, msgAccept)
	recv(t, g.stopped)

	// Media closed by the other side ends the stream.
	if err := media.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, st.Done())
	r.want(sigGetConfig, []byte{1 << 2}, msgReject, errBadState)
}

func TestAcceptorAbort(t *testing.T) {
	g := newAcpRig(t, false)
	r := g.r
	r.want(sigSetConfig, append([]byte{1 << 2, 4 << 2}, sbcConfig...), msgAccept)
	st := g.stream(t)
	r.want(sigAbort, []byte{1 << 2}, msgAccept)
	waitDone(t, st.Done())

	r.want(sigSetConfig, append([]byte{1 << 2, 4 << 2}, sbcConfig...), msgAccept)
	st = g.stream(t)
	r.want(sigClose, []byte{1 << 2}, msgAccept)
	waitDone(t, st.Done())

	// The end of the session ends its stream.
	r.want(sigSetConfig, append([]byte{1 << 2, 4 << 2}, sbcConfig...), msgAccept)
	st = g.stream(t)
	if err := r.sig.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, st.Done())
}

// A sink reports its delay once configured (AVDTP v1.3 section 8.19).
func TestAcceptorSinkReportsDelay(t *testing.T) {
	air := sim.NewAir()
	snk := &Endpoint{SEID: 1, Sink: true, Caps: sbcCaps(true)}
	a := newPeer(t, air, addrA, func(m *l2cap.Mux) *Agent { return New(m, snk) })
	r := newRaw(t, a, newPeer(t, air, addrB, nil))
	r.want(sigSetConfig, append([]byte{1 << 2, 4 << 2}, append(sbcConfig, catDelayReporting, 0)...), msgAccept)
	p, err := r.sig.Read(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if p[0]&3 != msgCommand || p[1] != sigDelayReport || !bytes.Equal(p[2:], []byte{4 << 2, 0x05, 0xDC}) {
		t.Fatalf("delay report % x", p)
	}
	if err := r.sig.Send([]byte{p[0]&0xF0 | msgAccept, sigDelayReport}); err != nil {
		t.Fatal(err)
	}
}
