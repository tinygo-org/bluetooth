// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"bytes"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

type rig struct {
	src, snk         *peer
	srcSBC, srcAAC   *Endpoint
	snkSBC, snkAAC   *Endpoint
	sessions         chan *Session
	started, stopped chan *Stream
	link             *l2cap.Link
}

// newRig makes a source and a sink, each with an SBC and an AAC end point.
func newRig(t *testing.T) *rig {
	t.Helper()
	air := sim.NewAir()
	r := &rig{
		srcSBC:   &Endpoint{SEID: 1, Caps: sbcCaps(true)},
		srcAAC:   &Endpoint{SEID: 2, Caps: aacCaps()},
		snkSBC:   &Endpoint{SEID: 1, Sink: true, Caps: sbcCaps(true)},
		snkAAC:   &Endpoint{SEID: 2, Sink: true, Caps: aacCaps()},
		sessions: make(chan *Session, 1),
		started:  make(chan *Stream, 4),
		stopped:  make(chan *Stream, 4),
	}
	for _, e := range []*Endpoint{r.snkSBC, r.snkAAC} {
		e.OnStart = func(st *Stream) { r.started <- st }
		e.OnStop = func(st *Stream) { r.stopped <- st }
	}
	r.src = newPeer(t, air, addrA, func(m *l2cap.Mux) *Agent { return New(m, r.srcSBC, r.srcAAC) })
	r.snk = newPeer(t, air, addrB, func(m *l2cap.Mux) *Agent {
		a := New(m, r.snkSBC, r.snkAAC)
		a.OnSession = func(s *Session) { r.sessions <- s }
		return a
	})
	r.link = r.src.connect(t, r.snk)
	return r
}

func TestStreamSBC(t *testing.T) {
	r := newRig(t)
	s, err := r.src.a.Connect(r.link)
	if err != nil {
		t.Fatal(err)
	}
	if s2, err := r.src.a.Connect(r.link); err != nil || s2 != s {
		t.Fatalf("second Connect: %v %v", s2, err)
	}
	if r.src.a.SessionOn(r.link) != s {
		t.Fatal("SessionOn")
	}
	if s.Link() != r.link {
		t.Fatal("Link")
	}

	rs, err := s.Discover()
	if err != nil {
		t.Fatal(err)
	}
	want := []Remote{{SEID: 1, Sink: true, Audio: true}, {SEID: 2, Sink: true, Audio: true}}
	if len(rs) != 2 || rs[0] != want[0] || rs[1] != want[1] {
		t.Fatalf("Discover: %+v", rs)
	}
	caps, ok, err := s.Capabilities(1)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if caps.Codec != CodecSBC || caps.SBC != AllSBC || !caps.DelayReporting {
		t.Fatalf("caps: %+v", caps)
	}
	cfg, err := Choose(caps.SBC, 53)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Configure(r.srcSBC, 1, cfg, caps.DelayReporting)
	if err != nil {
		t.Fatal(err)
	}
	if st.Config != cfg || st.Codec != CodecSBC || st.Endpoint() != r.srcSBC || st.Link() != r.link {
		t.Fatalf("stream: %+v", st)
	}
	ss := recv(t, r.sessions)
	sst := ss.Stream()
	if sst == nil {
		t.Fatal("no stream on the sink")
	}
	if err := sst.WaitOpen(time.Second); err != nil {
		t.Fatal(err)
	}
	if sst.Config != cfg || sst.Endpoint() != r.snkSBC {
		t.Fatalf("sink stream: %+v", sst)
	}
	if rs, _ := s.Discover(); !rs[0].InUse || rs[1].InUse {
		t.Fatalf("in use: %+v", rs)
	}

	// The sink reports its delay once configured (AVDTP v1.3 section 8.19).
	eventually(t, "no delay report", func() bool { _, ok := st.Delay(); return ok })
	if d, _ := st.Delay(); d != sst.SinkDelay {
		t.Fatalf("delay %v", d)
	}

	if st.MTU() == 0 || st.MediaRoom() != st.MTU()-mediaHeader {
		t.Fatalf("MTU %d, room %d", st.MTU(), st.MediaRoom())
	}
	if err := st.Send([]byte{1}, 1, 0); err != errNotStreaming {
		t.Fatalf("Send before Start: %v", err)
	}

	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	if recv(t, r.started) != sst || !st.Streaming() || !sst.Streaming() {
		t.Fatal("not streaming")
	}
	if err := st.Start(); err != nil {
		t.Fatalf("Start again: %v", err)
	}

	frames := []byte("frame one frame two ")
	if err := st.Send(frames, 2, 1234); err != nil {
		t.Fatal(err)
	}
	m, err := sst.Read(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if m.Seq != 0 || m.TS != 1234 || m.N != 2 || m.Packets != 1 || !bytes.Equal(m.Frames, frames) {
		t.Fatalf("media %+v", m)
	}
	if err := st.Send(frames, 1, 2468); err != nil {
		t.Fatal(err)
	}
	if m, err := sst.Read(time.Second); err != nil || m.Seq != 1 || m.TS != 2468 {
		t.Fatalf("second packet %+v %v", m, err)
	}
	if _, err := sst.Read(10 * time.Millisecond); err == nil || err == ErrClosed {
		t.Fatalf("Read with nothing sent: %v", err)
	}
	if err := st.Send(frames, 0, 0); err != errTooMany {
		t.Fatal(err)
	}
	if err := st.Send(frames, 16, 0); err != errTooMany {
		t.Fatal(err)
	}
	if err := st.Send(make([]byte, st.MediaRoom()+1), 1, 0); err != l2cap.ErrTooBig {
		t.Fatal(err)
	}
	if err := st.SendAAC(frames, 0); err != errNotAAC {
		t.Fatal(err)
	}

	if err := st.Suspend(); err != nil {
		t.Fatal(err)
	}
	if recv(t, r.stopped) != sst || st.Streaming() || sst.Streaming() {
		t.Fatal("still streaming")
	}
	if err := st.Suspend(); err != nil {
		t.Fatalf("Suspend again: %v", err)
	}

	// The sink can start and suspend too.
	if err := sst.Start(); err != nil {
		t.Fatal(err)
	}
	recv(t, r.started)
	if !st.Streaming() {
		t.Fatal("source not streaming")
	}
	if err := sst.Suspend(); err != nil {
		t.Fatal(err)
	}
	recv(t, r.stopped)
	if st.Streaming() {
		t.Fatal("source still streaming")
	}

	done := make(chan struct{})
	st.OnDone(func() { close(done) })
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, st.Done())
	waitDone(t, done)
	waitDone(t, sst.Done())
	done2 := make(chan struct{})
	st.OnDone(func() { close(done2) })
	waitDone(t, done2)
	if err := st.Close(); err != nil {
		t.Fatalf("Close again: %v", err)
	}
	if err := st.Start(); err != ErrClosed {
		t.Fatalf("Start after Close: %v", err)
	}
	if _, err := sst.Read(time.Second); err != ErrClosed {
		t.Fatalf("Read after Close: %v", err)
	}
	if st.MTU() != 0 {
		t.Fatal("MTU after Close")
	}

	// Both end points are free again.
	st, err = s.Configure(r.srcSBC, 1, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, s.Done())
	waitDone(t, st.Done())
	waitDone(t, ss.Done())
	if _, err := s.Discover(); err == nil {
		t.Fatal("Discover after Close")
	}
	if r.src.a.SessionOn(r.link) != nil {
		t.Fatal("session kept")
	}
}

func TestStreamAAC(t *testing.T) {
	r := newRig(t)
	s, err := r.src.a.Connect(r.link)
	if err != nil {
		t.Fatal(err)
	}
	caps, ok, err := s.Capabilities(2)
	if err != nil || !ok || caps.Codec != CodecAAC || caps.AAC == nil || *caps.AAC != *aacCaps().AAC {
		t.Fatalf("caps %+v %v %v", caps, ok, err)
	}
	cfg, err := ChooseAAC(*caps.AAC, AACBitrate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfigureAAC(r.srcSBC, 2, cfg, false); err != errWrongCodec {
		t.Fatalf("SBC end point: %v", err)
	}
	st, err := s.ConfigureAAC(r.srcAAC, 2, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if st.AAC != cfg || st.Codec != CodecAAC {
		t.Fatalf("stream %+v", st)
	}
	ss := recv(t, r.sessions)
	sst := ss.Stream()
	if err := sst.WaitOpen(time.Second); err != nil {
		t.Fatal(err)
	}
	if sst.AAC != cfg {
		t.Fatalf("sink AAC %+v", sst.AAC)
	}
	if _, ok := st.Delay(); ok {
		t.Fatal("delay without delay reporting")
	}

	if err := st.SendAAC([]byte{1}, 0); err != errNotStreaming {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	recv(t, r.started)
	if err := st.SendAAC(nil, 0); err != errEmpty {
		t.Fatal(err)
	}
	if st.MediaRoomAAC() != st.MTU()-rtpHeader {
		t.Fatal("MediaRoomAAC")
	}

	// A frame over the MTU goes in three packets with one timestamp (RFC 3016).
	el := make([]byte, 2*st.MediaRoomAAC()+10)
	for i := range el {
		el[i] = byte(i)
	}
	if err := st.SendAAC(el, 1024); err != nil {
		t.Fatal(err)
	}
	m, err := sst.Read(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if m.TS != 1024 || m.Packets != 3 || m.N != 1 || !bytes.Equal(m.Frames, el) {
		t.Fatalf("frame ts %d packets %d n %d len %d", m.TS, m.Packets, m.N, len(m.Frames))
	}
	small := []byte("small frame")
	if err := st.SendAAC(small, 2048); err != nil {
		t.Fatal(err)
	}
	if m, err := sst.Read(time.Second); err != nil || m.Packets != 1 || !bytes.Equal(m.Frames, small) {
		t.Fatalf("small frame %+v %v", m, err)
	}

	// Closing the sink's session ends both streams.
	if err := ss.Close(); err != nil {
		t.Fatal(err)
	}
	waitDone(t, sst.Done())
	waitDone(t, st.Done())
	waitDone(t, s.Done())
	recv(t, r.stopped)
}

func TestConfigureBusy(t *testing.T) {
	r := newRig(t)
	s, err := r.src.a.Connect(r.link)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := Choose(AllSBC, 53)
	st, err := s.Configure(r.srcSBC, 1, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Configure(r.srcSBC, 1, cfg, false); err != Error(errSEPInUse) {
		t.Fatalf("same end point: %v", err)
	}
	acfg, _ := ChooseAAC(*aacCaps().AAC, AACBitrate)
	if _, err := s.ConfigureAAC(r.srcAAC, 2, acfg, false); err != Error(errSEPInUse) {
		t.Fatalf("second stream: %v", err)
	}
	// srcAAC is free again after the refusal.
	r.srcAAC.mu.Lock()
	inUse := r.srcAAC.inUse
	r.srcAAC.mu.Unlock()
	if inUse {
		t.Fatal("srcAAC left in use")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

// The media channel closing ends the stream, and Read on the sink says so.
func TestMediaClosed(t *testing.T) {
	r := newRig(t)
	s, err := r.src.a.Connect(r.link)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := Choose(AllSBC, 53)
	st, err := s.Configure(r.srcSBC, 1, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	sst := recv(t, r.sessions).Stream()
	if err := sst.WaitOpen(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	recv(t, r.started)
	st.mu.Lock()
	media := st.media
	st.mu.Unlock()
	read := make(chan error, 1)
	go func() {
		_, err := sst.Read(0)
		read <- err
	}()
	time.Sleep(20 * time.Millisecond)
	media.Close()
	if err := recv(t, read); err != ErrClosed {
		t.Fatalf("Read: %v", err)
	}
	waitDone(t, sst.Done())
	waitDone(t, st.Done())
	recv(t, r.stopped)
}
