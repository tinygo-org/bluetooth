// SPDX-License-Identifier: BSD-3-Clause

package l2cap

import (
	"bytes"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/hcihost"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/sim"
)

type sig struct {
	code, ident byte
	data        []byte
}

// peer is the far side of a link. It sends raw signaling and sees the answers.
type peer struct {
	c    *hcihost.Conn
	sigs chan sig
}

// tapPair connects two hosts. setup, if set, changes the near mux first.
func tapPair(t *testing.T, setup func(*Mux)) (*Link, *Mux, *peer) {
	air := sim.NewAir()
	var pm *Mux
	p := &peer{sigs: make(chan sig, 32)}
	conns := make(chan *hcihost.Conn, 1)
	pico := simhost.New(t, air.Controller(classic.Addr{1, 2, 3, 4, 5, 6}), classic.MemKeys{}, func(h *hcihost.Host) {
		pm = New(h)
		if setup != nil {
			setup(pm)
		}
	})
	spk := simhost.New(t, air.Controller(classic.Addr{6, 5, 4, 3, 2, 1}), classic.MemKeys{}, func(h *hcihost.Host) {
		New(h)
		h.Discoverable = true
		connected := h.OnConnect
		h.OnConnect = func(c *hcihost.Conn) {
			connected(c)
			conns <- c
			data := c.Data
			c.Data = func(pdu []byte) {
				if len(pdu) >= 8 && le16(pdu[2:]) == cidSignal {
					select {
					case p.sigs <- sig{pdu[4], pdu[5], append([]byte(nil), pdu[8:]...)}:
					default:
					}
				}
				data(pdu)
			}
		}
	})
	c, err := pico.Connect(spk.Addr())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case p.c = <-conns:
	case <-time.After(2 * time.Second):
		t.Fatal("the far side saw no link")
	}
	return pm.Link(c), pm, p
}

func (p *peer) send(t *testing.T, code, ident byte, data ...byte) {
	t.Helper()
	b := []byte{0, 0, cidSignal, 0, code, ident, byte(len(data)), byte(len(data) >> 8)}
	b = append(b, data...)
	putLE16(b, uint16(len(b)-4))
	if err := p.c.Send(b); err != nil {
		t.Fatal(err)
	}
}

// expect waits for the next signaling packet and checks it.
func (p *peer) expect(t *testing.T, code, ident byte, data ...byte) {
	t.Helper()
	select {
	case s := <-p.sigs:
		if s.code != code || s.ident != ident || !bytes.Equal(s.data, data) {
			t.Fatalf("got code %#x ident %d %x, want %#x %d %x", s.code, s.ident, s.data, code, ident, data)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("no answer %#x", code)
	}
}

// Echo, information and reject answers (Core v5.4 Vol 3 Part A section 4).
func TestSignalAnswers(t *testing.T) {
	_, _, p := tapPair(t, nil)
	p.send(t, sigEchoReq, 1, 'h', 'i')
	p.expect(t, sigEchoRsp, 1, 'h', 'i')
	p.send(t, sigInfoReq, 2, 0x02, 0x00)
	p.expect(t, sigInfoRsp, 2, 0x02, 0x00, 0, 0, 0, 0, 0, 0)
	p.send(t, sigInfoReq, 3, 0x03, 0x00)
	p.expect(t, sigInfoRsp, 3, 0x03, 0x00, 0x01, 0x00)
	p.send(t, 0x30, 4)
	p.expect(t, sigReject, 4, 0, 0)
	p.send(t, sigConfigReq, 5, 0x99, 0x00, 0, 0)
	p.expect(t, sigReject, 5, 0x02, 0x00, 0x99, 0x00, 0, 0)
}

// Short commands and answers for unknown channels get no answer.
func TestSignalIgnored(t *testing.T) {
	_, _, p := tapPair(t, nil)
	p.send(t, sigConnReq, 1, 1, 0)
	p.send(t, sigConnRsp, 2, 0x40, 0, 0x40, 0)
	p.send(t, sigConnRsp, 3, 0x40, 0, 0x99, 0, 0, 0, 0, 0)
	p.send(t, sigConfigReq, 4, 0x40, 0)
	p.send(t, sigConfigRsp, 5, 0x40, 0, 0, 0)
	p.send(t, sigConfigRsp, 6, 0x99, 0, 0, 0, 0, 0)
	p.send(t, sigDisconnReq, 7, 0x40, 0)
	p.send(t, sigDisconnRsp, 8, 0x40, 0)
	p.send(t, sigInfoReq, 9, 2)
	p.send(t, sigEchoReq, 10)
	p.expect(t, sigEchoRsp, 10)
}

// The far side opens a channel with raw signaling. Unknown options that are
// not hints are refused (Core v5.4 Vol 3 Part A section 5).
func TestIncomingChannel(t *testing.T) {
	l, pm, p := tapPair(t, nil)
	accepted := make(chan *Channel, 1)
	pm.Listen(0x1001, func(ch *Channel) { accepted <- ch })
	p.send(t, sigConnReq, 1, 0x01, 0x10, 0x70, 0x00)
	var local uint16
	select {
	case s := <-p.sigs:
		if s.code != sigConnRsp || len(s.data) != 8 || le16(s.data[2:]) != 0x70 || le16(s.data[4:]) != 0 {
			t.Fatalf("connect answer %#x %x", s.code, s.data)
		}
		local = le16(s.data)
	case <-time.After(2 * time.Second):
		t.Fatal("no connect answer")
	}
	p.expect(t, sigConfigReq, 1, 0x70, 0, 0, 0, 0x01, 2, 0xA0, 0x02) // MTU 672
	lo, hi := byte(local), byte(local>>8)
	p.send(t, sigConnRsp, 2, 0x70, 0, lo, hi, 0, 0, 0, 0) // a second success sends no second config
	rfc := []byte{0x04, 9, 1, 0, 0, 0, 0, 0, 0, 0, 0}
	p.send(t, sigConfigReq, 3, append([]byte{lo, hi, 0, 0, 0x02, 2, 0xFF, 0xFF, 0x85, 1, 0}, rfc...)...)
	p.expect(t, sigConfigRsp, 3, append([]byte{0x70, 0, 0, 0, 0x03, 0}, rfc...)...)
	p.send(t, sigConfigReq, 4, lo, hi, 0, 0, 0x01, 2, 0x00, 0x02)
	p.expect(t, sigConfigRsp, 4, 0x70, 0, 0, 0, 0, 0)
	p.send(t, sigConfigRsp, 5, lo, hi, 0, 0, 0, 0)
	var ch *Channel
	select {
	case ch = <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("not accepted")
	}
	if ch.RemoteMTU != 512 || ch.Link() != l {
		t.Fatalf("remote MTU %d", ch.RemoteMTU)
	}
	p.send(t, sigConfigRsp, 6, lo, hi, 0, 0, 0, 0) // again, after the channel opened
	closed := make(chan struct{}, 2)
	ch.OnClose(func() { closed <- struct{}{} })
	p.send(t, sigDisconnReq, 7, lo, hi, 0x70, 0)
	p.expect(t, sigDisconnRsp, 7, lo, hi, 0x70, 0)
	for i := 0; i < 2; i++ {
		select {
		case <-closed:
		case <-time.After(2 * time.Second):
			t.Fatal("OnClose not called")
		}
		ch.OnClose(func() { closed <- struct{}{} })
	}
	if err := ch.Send([]byte{1}); err != ErrClosed {
		t.Fatalf("send on a closed channel: %v", err)
	}
	if err := ch.Close(); err != nil {
		t.Fatalf("close again: %v", err)
	}
}

// A link with receive slots gives them back when it closes, and OnLink sees it.
func TestLinkSlotsAndOnLink(t *testing.T) {
	links := make(chan *Link, 1)
	l, pm, _ := tapPair(t, func(m *Mux) {
		m.RxSlots = 4
		m.OnLink = func(l *Link) { links <- l }
	})
	if got := <-links; got != l || l.ring == nil {
		t.Fatal("OnLink got another link, or no ring")
	}
	l.Conn().Close()
	<-l.Conn().Closed()
	if _, err := l.Open(PSMSDP); err == nil {
		t.Fatal("opened a channel on a closed link")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		pm.mu.Lock()
		n := len(pm.spare)
		pm.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d spare rings", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Malformed packets are dropped.
func TestBadPackets(t *testing.T) {
	l := &Link{chans: map[uint16]*Channel{}}
	for _, b := range [][]byte{
		{1, 0},
		{9, 0, 0x40, 0},
		{4, 0, cidSignal, 0, sigEchoReq, 1, 9, 0},
		{1, 0, 0x40, 0, 1},
	} {
		l.packet(pkt{b: b})
	}
}

func TestIdentWraps(t *testing.T) {
	l := &Link{ident: 0xFF}
	if id := l.newIdent(); id != 1 {
		t.Fatalf("ident %d after 0xFF", id)
	}
}

func TestByRemote(t *testing.T) {
	a := &Channel{local: 0x40, remote: 0x81}
	b := &Channel{local: 0x41, remote: 0x82}
	l := &Link{chans: map[uint16]*Channel{0x40: a, 0x41: b}}
	if l.byRemote(0x82) != b || l.byRemote(0x83) != nil {
		t.Fatal("wrong channel")
	}
}

func TestConnErrorText(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range []ConnError{2, 3, 4, 5} {
		seen[e.Error()] = true
	}
	if len(seen) != 4 {
		t.Fatalf("%d texts for 4 errors", len(seen))
	}
}
