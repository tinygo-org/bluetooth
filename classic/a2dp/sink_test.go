// SPDX-License-Identifier: BSD-3-Clause

package a2dp_test

import (
	"sync"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/sdp"
	"tinygo.org/x/bluetooth/classic/sim"
)

var phoneAddr = classic.Addr{0x99, 0x88, 0x77, 0x66, 0x55, 0x44}

// sinkSetup is a sink (microcontroller settings) and a phone to play to it.
func sinkSetup(t *testing.T, pairable func() bool) (*a2dp.Sink, *a2dp.Source, classic.MemKeys) {
	t.Helper()
	air := sim.NewAir()
	sc := air.Controller(picoAddr)
	keys := classic.MemKeys{}
	h := simhost.NewHost(t, sc, keys)
	h.Name = "Test sink"
	h.Pairable = func(classic.Addr) bool { return pairable() }
	sink := a2dp.NewSink(h)
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	if err := h.SetScan(true, true); err != nil {
		t.Fatal(err)
	}
	pc := air.Controller(phoneAddr)
	ph := simhost.NewHost(t, pc, classic.MemKeys{})
	ph.Name = "Test phone"
	phone := a2dp.NewSource(ph)
	if err := ph.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close(); sc.Close() })
	return sink, phone, keys
}

// A phone pairs and plays; the sink hands on every frame undecoded.
func TestSinkTakesAStream(t *testing.T) {
	sink, phone, keys := sinkSetup(t, func() bool { return true })
	var mu sync.Mutex
	var got []byte
	var frames, packets int
	var cfg avdtp.SBC
	started := make(chan struct{}, 1)
	sink.OnStream = func(st *avdtp.Stream) {
		cfg = st.Config
		started <- struct{}{}
		for st.Streaming() {
			m, err := st.Read(200 * time.Millisecond)
			if err != nil {
				continue
			}
			mu.Lock()
			got = append(got, m.Frames...)
			frames += m.N
			packets++
			mu.Unlock()
		}
	}
	ds, err := phone.Speakers(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Name != "Test sink" || ds[0].Class != classic.ClassLoudspeaker {
		t.Fatalf("found %+v", ds)
	}
	st, err := phone.Connect(ds[0].Addr)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := keys.Key(phoneAddr); !ok {
		t.Error("the sink kept no key for the phone")
	}
	pcm := tone(2 * time.Second)
	play(t, st, pcm, nil)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("no stream started")
	}
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if cfg.Freqs != avdtp.Freq44100 {
		t.Errorf("configured %+v", cfg)
	}
	want := len(pcm) / 2 / cfg.Codec(a2dp.MaxBitpool).FrameSamples()
	if frames < want-15 || packets == 0 {
		t.Errorf("got %d frames in %d packets, want about %d", frames, packets, want)
	}
	if fl := cfg.Codec(int(cfg.MaxBitpool)).FrameLen(); len(got) != frames*fl {
		t.Errorf("%d bytes for %d frames of %d", len(got), frames, fl)
	}
}

// Not pairable: a new phone can't pair, a known one connects.
func TestSinkPairsOnlyWhenAsked(t *testing.T) {
	open := false
	var mu sync.Mutex
	sink, phone, keys := sinkSetup(t, func() bool { mu.Lock(); defer mu.Unlock(); return open })
	_ = sink
	if _, err := phone.Connect(picoAddr); err == nil {
		t.Fatal("paired while not pairable")
	}
	if _, ok := keys.Key(phoneAddr); ok {
		t.Fatal("kept a key while not pairable")
	}
	mu.Lock()
	open = true
	mu.Unlock()
	st, err := phone.Connect(picoAddr)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	phone.Host.DisconnectAll()
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	open = false
	mu.Unlock()
	st, err = phone.Connect(picoAddr)
	if err != nil {
		t.Fatalf("a known phone couldn't connect: %v", err)
	}
	st.Close()
}

// A PIN device retries until the sink answers its PIN.
func TestSinkPairsWithAPIN(t *testing.T) {
	air := sim.NewAir()
	sc := air.Controller(picoAddr)
	keys := classic.MemKeys{}
	h := simhost.NewHost(t, sc, keys)
	h.Name = "Test sink"
	open := true
	h.Pairable = func(classic.Addr) bool { return open }
	a2dp.NewSink(h)
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	tc := air.Controller(phoneAddr)
	tc.Legacy = true
	th := simhost.NewHost(t, tc, classic.MemKeys{})
	th.Name = "Turntable"
	th.PINs = []string{"1234"} // its fixed PIN
	turntable := a2dp.NewSource(th)
	if err := th.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tc.Close(); sc.Close() })
	var st *avdtp.Stream
	var err error
	for try := 0; try < 4 && st == nil; try++ {
		st, err = turntable.Connect(picoAddr)
	}
	if err != nil || st == nil {
		t.Fatalf("never paired: %v", err)
	}
	if _, ok := keys.Key(phoneAddr); !ok {
		t.Error("no key kept")
	}
	st.Close()
}

// A called-back source that sets up no stream gets one from the sink.
func TestSinkStartsACalledSource(t *testing.T) {
	sink, phone, _ := sinkSetup(t, func() bool { return true })
	started := make(chan *avdtp.Stream, 2)
	sink.OnStream = func(st *avdtp.Stream) { started <- st }
	ds, err := phone.Speakers(2 * time.Second)
	if err != nil || len(ds) != 1 {
		t.Fatalf("found %v, %v", ds, err)
	}
	st, err := phone.Connect(ds[0].Addr) // pairs
	if err != nil {
		t.Fatal(err)
	}
	<-started
	st.Link().Conn().Close()
	time.Sleep(500 * time.Millisecond)
	if err := phone.Host.SetScan(true, false); err != nil {
		t.Fatal(err)
	}
	got, err := sink.Connect(phoneAddr)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || !got.Streaming() {
		t.Fatalf("stream %v, not streaming", got)
	}
	select {
	case s := <-started:
		if s != got {
			t.Error("told of another stream")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnStream not told")
	}
}

// With two end points a second source gets its own stream.
func TestSinkTakesASecondSource(t *testing.T) {
	air := sim.NewAir()
	sc := air.Controller(picoAddr)
	h := simhost.NewHost(t, sc, classic.MemKeys{})
	h.Name = "Test sink"
	h.Pairable = func(classic.Addr) bool { return true }
	sink := a2dp.NewSinkFor(h, 2)
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	if err := h.SetScan(true, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sc.Close() })
	started := make(chan classic.Addr, 2)
	sink.OnStream = func(st *avdtp.Stream) {
		started <- st.Link().Conn().Addr
		for st.Streaming() {
			st.Read(200 * time.Millisecond)
		}
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	for i, a := range []classic.Addr{phoneAddr, {0x11, 0x22, 0x33, 0x44, 0x55, 0x66}} {
		pc := air.Controller(a)
		t.Cleanup(func() { pc.Close() })
		ph := simhost.NewHost(t, pc, classic.MemKeys{})
		ph.Name = "Test source"
		src := a2dp.NewSource(ph)
		if err := ph.Init(); err != nil {
			t.Fatal(err)
		}
		st, err := src.Connect(picoAddr)
		if err != nil {
			t.Fatalf("source %d: %v", i+1, err)
		}
		wg.Add(1)
		go func() { defer wg.Done(); play(t, st, tone(time.Second), nil) }()
		select {
		case got := <-started:
			if got != a {
				t.Errorf("source %d: started %s", i+1, got)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("source %d: no stream started", i+1)
		}
	}
}

// Both sides start the stream at once: both succeed and OnStream runs once.
func TestBothStartAtOnce(t *testing.T) {
	sink, phone, _ := sinkSetup(t, func() bool { return true })
	var mu sync.Mutex
	var sst *avdtp.Stream
	streams := 0
	sink.OnStream = func(st *avdtp.Stream) {
		mu.Lock()
		sst = st
		streams++
		mu.Unlock()
	}
	ds, err := phone.Speakers(2 * time.Second)
	if err != nil || len(ds) != 1 {
		t.Fatalf("found %+v %v", ds, err)
	}
	st, err := phone.Connect(ds[0].Addr)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		time.Sleep(100 * time.Millisecond)
		if err := st.Suspend(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		mu.Lock()
		other := sst
		mu.Unlock()
		errs := make(chan error, 2)
		go func() { errs <- st.Start() }()
		go func() { errs <- other.Start() }()
		for k := 0; k < 2; k++ {
			if err := <-errs; err != nil {
				t.Fatalf("start %d: %v", i, err)
			}
		}
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if streams != 11 {
		t.Fatalf("OnStream ran %d times for 11 starts", streams)
	}
}

// A phone finds a remote control target with a volume (category 2, AVRCP
// 1.4 or later), sets the sink's volume, and hears when the sink changes it.
func TestSinkVolume(t *testing.T) {
	sink, phone, _ := sinkSetup(t, func() bool { return true })
	set := make(chan byte, 8)
	sink.OnVolume = func(v byte) { set <- v }
	told := make(chan byte, 8)
	phone.OnVolume = func(_ *avdtp.Stream, v byte) { told <- v }
	st, err := phone.Connect(picoAddr)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := sdp.Find(st.Link(), sdp.UUIDRemoteTG)
	if err != nil || len(recs) != 1 {
		t.Fatalf("remote control target records: %d, %v", len(recs), err)
	}
	if f := recs[0].Features(); f&sdp.AVRCPMonitor == 0 {
		t.Errorf("target features %#x: no category 2", f)
	}
	if v := recs[0].Profile(sdp.UUIDRemote); v < 0x0104 {
		t.Errorf("AVRCP version %#x: absolute volume needs 1.4", v)
	}
	wait := func(what string, ch <-chan byte, want byte) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case v := <-ch:
				if v == want {
					return
				}
			case <-deadline:
				t.Fatalf("%s: %d never came", what, want)
			}
		}
	}
	wait("the sink's volume at connect", told, 64)
	rs := sink.RC.Session(sink.Mux.Link(sink.Host.Conn(phoneAddr)))
	if rs == nil || rs.SetsVolume() {
		t.Fatalf("session %v sets the volume before the phone did", rs)
	}
	for _, v := range []byte{40, 127, 0} {
		if got, err := phone.SetVolume(st, v); err != nil || got != v {
			t.Fatalf("phone set %d: took %d, %v", v, got, err)
		}
		wait("the phone's volume", set, v)
	}
	if !rs.SetsVolume() {
		t.Error("the phone set the volume, the session does not say so")
	}
	sink.RC.SetVolume(88)
	wait("the sink's change", told, 88)
	sink.RC.SetVolume(20) // the phone registered again after the last change
	wait("the sink's next change", told, 20)
}
