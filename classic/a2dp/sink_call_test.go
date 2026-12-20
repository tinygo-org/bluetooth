// SPDX-License-Identifier: BSD-3-Clause

package a2dp_test

import (
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/l2cap"
	"tinygo.org/x/bluetooth/classic/sim"
)

// A called-back source opens a stream but does not start it. The sink starts it.
func TestSinkStartsTheSourcesStream(t *testing.T) {
	t.Parallel()
	if got := callBack(t, false); got == nil || !got.Streaming() {
		t.Fatalf("stream %v, not streaming", got)
	}
}

// A called-back source opens and starts its own stream. The sink takes it as is.
func TestSinkTakesTheSourcesStream(t *testing.T) {
	t.Parallel()
	if got := callBack(t, true); got != nil {
		t.Fatalf("stream %v, want none", got)
	}
}

// callBack pairs a source, then has the sink call it back. The source sets up
// a stream itself, and starts it if start is set.
func callBack(t *testing.T, start bool) *avdtp.Stream {
	sink, phone, _ := sinkSetup(t, func() bool { return true })
	started := make(chan *avdtp.Stream, 2)
	sink.OnStream = func(st *avdtp.Stream) { started <- st }
	stopped := make(chan *avdtp.Stream, 2)
	sink.OnStop = func(st *avdtp.Stream) { stopped <- st }
	st, err := phone.Connect(picoAddr) // pairs
	if err != nil {
		t.Fatal(err)
	}
	<-started
	st.Link().Conn().Close()
	<-stopped
	time.Sleep(200 * time.Millisecond)
	if err := phone.Host.SetScan(true, false); err != nil {
		t.Fatal(err)
	}
	opened := make(chan error, 1)
	phone.Mux.OnLink = func(l *l2cap.Link) {
		go func() { opened <- openOnly(phone, l, start) }()
	}
	got, err := sink.Connect(phoneAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-opened; err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("OnStream not told")
	}
	return got
}

// openOnly sets up an SBC stream from the source on l, started if start is set.
func openOnly(src *a2dp.Source, l *l2cap.Link, start bool) error {
	sess, err := src.AV.Connect(l)
	if err != nil {
		return err
	}
	eps, err := sess.Discover()
	if err != nil {
		return err
	}
	for _, r := range eps {
		if !r.Sink {
			continue
		}
		caps, _, err := sess.Capabilities(r.SEID)
		if err != nil {
			return err
		}
		cfg, err := avdtp.Choose(caps.SBC, a2dp.MaxBitpool)
		if err != nil {
			return err
		}
		st, err := sess.Configure(src.EP, r.SEID, cfg, caps.DelayReporting)
		if err != nil || !start {
			return err
		}
		return st.Start()
	}
	return a2dp.ErrNoSink
}

// The sink calls a device with no audio source, another sink.
func TestSinkCallsASink(t *testing.T) {
	t.Parallel()
	air := sim.NewAir()
	var sinks []*a2dp.Sink
	for _, a := range []classic.Addr{picoAddr, phoneAddr} {
		c := air.Controller(a)
		t.Cleanup(func() { c.Close() })
		h := simhost.NewHost(t, c, classic.MemKeys{})
		h.Pairable = func(classic.Addr) bool { return true }
		sinks = append(sinks, a2dp.NewSink(h))
		if err := h.Init(); err != nil {
			t.Fatal(err)
		}
		if err := h.SetScan(true, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := sinks[0].Connect(phoneAddr); err != a2dp.ErrNoSource {
		t.Fatalf("got %v, want %v", err, a2dp.ErrNoSource)
	}
}

// The sink calls a source that refuses to pair.
func TestSinkCallsARefusingSource(t *testing.T) {
	sink, phone, _ := sinkSetup(t, func() bool { return true })
	phone.Host.Pairable = func(classic.Addr) bool { return false }
	if err := phone.Host.SetScan(true, false); err != nil {
		t.Fatal(err)
	}
	if st, err := sink.Connect(phoneAddr); err == nil {
		t.Fatalf("connected to a source that refused to pair: %v", st)
	}
}

// The sink calls a device that is not there.
func TestSinkCallsNobody(t *testing.T) {
	sink, _, _ := sinkSetup(t, func() bool { return true })
	if _, err := sink.Connect(classic.Addr{1, 1, 1, 1, 1, 1}); err == nil {
		t.Fatal("connected to nobody")
	}
}
