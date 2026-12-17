// SPDX-License-Identifier: BSD-3-Clause

package a2dp_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/avrcp"
	"tinygo.org/x/bluetooth/classic/internal/simhost"
	"tinygo.org/x/bluetooth/classic/sbc"
	"tinygo.org/x/bluetooth/classic/sim"
	"tinygo.org/x/bluetooth/classic/sim/speaker"
)

var (
	picoAddr    = classic.Addr{0x01, 0x00, 0x00, 0x43, 0xCC, 0x28}
	speakerAddr = classic.Addr{0x66, 0x55, 0x44, 0x33, 0x22, 0x11}
)

func setup(t *testing.T) (*sim.Air, *a2dp.Source, *sim.Controller, *speaker.Speaker) {
	t.Helper()
	return setupWith(t, speaker.New)
}

// setupWith is setup with a speaker made by newSpeaker.
func setupWith(t *testing.T, newSpeaker func(*sim.Air, classic.Addr, string) (*speaker.Speaker, error)) (*sim.Air, *a2dp.Source, *sim.Controller, *speaker.Speaker) {
	t.Helper()
	air := sim.NewAir()
	spk, err := newSpeaker(air, speakerAddr, "Portable speaker")
	if err != nil {
		t.Fatal(err)
	}
	pc := air.Controller(picoAddr)
	h := simhost.NewHost(t, pc, classic.MemKeys{})
	h.Name = "Test source"
	src := a2dp.NewSource(h)
	if err := h.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close(); spk.Close() })
	return air, src, pc, spk
}

// tone is d of a 1 kHz sine, stereo, at 44.1 kHz.
func tone(d time.Duration) []int16 {
	n := int(d.Seconds() * 44100)
	pcm := make([]int16, 2*n)
	for i := 0; i < n; i++ {
		v := int16(12000 * math.Sin(2*math.Pi*1000*float64(i)/44100))
		pcm[2*i], pcm[2*i+1] = v, v
	}
	return pcm
}

// play sends pcm in real time, 50 ms ahead; jam, if set, runs halfway.
func play(t *testing.T, st *avdtp.Stream, pcm []int16, jam func()) {
	t.Helper()
	cfg := st.Config.Codec(a2dp.MaxBitpool)
	enc, err := sbc.NewEncoder(cfg)
	if err != nil {
		t.Fatal(err)
	}
	per := st.MediaRoom() / cfg.FrameLen()
	if per > 15 {
		per = 15
	}
	fs := cfg.FrameSamples()
	frame := make([]byte, cfg.FrameLen())
	pkt := make([]byte, 0, per*cfg.FrameLen())
	start := time.Now()
	var ts uint32
	n := 0
	half := len(pcm) / 4
	for i := 0; i+2*fs <= len(pcm); i += 2 * fs {
		k, err := enc.Encode(pcm[i:i+2*fs], frame)
		if err != nil {
			t.Fatal(err)
		}
		pkt = append(pkt, frame[:k]...)
		n++
		if n < per && i+4*fs <= len(pcm) {
			continue
		}
		due := start.Add(time.Duration(ts)*time.Second/44100 - 50*time.Millisecond)
		time.Sleep(time.Until(due))
		if err := st.Send(pkt, n, ts); err != nil {
			t.Fatal(err)
		}
		ts += uint32(n * fs)
		pkt, n = pkt[:0], 0
		if jam != nil && i >= half {
			jam()
			jam = nil
		}
	}
	time.Sleep(200 * time.Millisecond) // let the last packets land
}

func TestPlayToSpeaker(t *testing.T) {
	_, src, pc, spk := setup(t)
	found, err := src.Speakers(2 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].Name != "Portable speaker" {
		t.Fatalf("found %+v", found)
	}
	st, err := src.Connect(found[0].Addr)
	if err != nil {
		t.Fatal(err)
	}
	if st.Config != (avdtp.SBC{Freqs: avdtp.Freq44100, Modes: avdtp.ModeJoint, Blocks: avdtp.Blocks16, Subbands: avdtp.Subbands8, Alloc: avdtp.AllocLoudness, MinBitpool: 2, MaxBitpool: 53}) {
		t.Fatalf("config %+v", st.Config)
	}
	time.Sleep(50 * time.Millisecond)
	if d, ok := st.Delay(); !ok || d != 150*time.Millisecond {
		t.Fatalf("delay report %v %v", d, ok)
	}
	pcm := tone(4 * time.Second)
	play(t, st, pcm, nil)

	s := spk.Stats()
	t.Logf("%+v; MTU %d", s, st.MTU())
	if !s.Started || s.Underruns != 0 || s.Lost != 0 {
		t.Fatalf("speaker: %+v", s)
	}
	if pc.Overrun != 0 {
		t.Fatalf("%d ACL packets over the controller's buffers", pc.Overrun)
	}
	checkTone(t, spk.SBC(), s.Frames)

	// Pause, play again, end.
	if err := st.Suspend(); err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	play(t, st, tone(500*time.Millisecond), nil)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if s := spk.Stats(); s.Streams != 2 || s.Underruns != 0 {
		t.Fatalf("after resume: %+v", s)
	}
}

// A jam longer than the speaker's buffer is counted as a stutter.
func TestJam(t *testing.T) {
	air, src, _, spk := setup(t)
	st, err := src.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	play(t, st, tone(2*time.Second), func() { air.Jam(600 * time.Millisecond) })
	s := spk.Stats()
	t.Logf("%+v", s)
	if s.Underruns == 0 || s.Silence < 200*time.Millisecond || s.Lost != 0 {
		t.Fatalf("speaker: %+v", s)
	}
}

// A paired speaker reconnects without pairing again.
func TestReconnect(t *testing.T) {
	_, src, _, spk := setup(t)
	for i := 0; i < 2; i++ {
		st, err := src.Connect(speakerAddr)
		if err != nil {
			t.Fatalf("connect %d: %v", i, err)
		}
		play(t, st, tone(300*time.Millisecond), nil)
		st.Close()
		if c, err := src.Host.Connect(speakerAddr); err == nil {
			c.Close()
		}
	}
	if len(spk.Keys) != 1 {
		t.Fatalf("speaker keys %d", len(spk.Keys))
	}
}

// checkTone decodes the speaker's frames with ffmpeg and checks the tone.
func checkTone(t *testing.T, frames []byte, n int) {
	if runtime.Compiler == "tinygo" {
		t.Log("TinyGo can't start ffmpeg: not decoding")
		return
	}
	path := os.Getenv("FFMPEG") // or ffmpeg on the PATH
	if path == "" {
		path = "ffmpeg"
	}
	ff, err := exec.LookPath(path)
	if err != nil {
		t.Log("no ffmpeg (set FFMPEG to its path): not decoding")
		return
	}
	dir := t.TempDir()
	in := filepath.Join(dir, "got.sbc")
	if err := os.WriteFile(in, frames, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(ff, "-v", "error", "-f", "sbc", "-i", in, "-f", "s16le", "-").Output()
	if err != nil {
		t.Fatal("ffmpeg:", err)
	}
	pcm := make([]int16, len(out)/2)
	_ = binary.Read(bytes.NewReader(out), binary.LittleEndian, pcm)
	if len(pcm) != n*128*2 {
		t.Fatalf("decoded %d samples, want %d", len(pcm), n*128*2)
	}
	var re, im, pow float64
	for i := 4410; i < len(pcm)/2; i++ {
		v := float64(pcm[2*i])
		a := 2 * math.Pi * 1000 * float64(i) / 44100
		re += v * math.Cos(a)
		im += v * math.Sin(a)
		pow += v * v
	}
	m := float64(len(pcm)/2 - 4410)
	tonePow := 2 * (re*re + im*im) / m / m
	frac := tonePow / (pow / m)
	t.Logf("decoded %d frames: %.4f of the power is the tone", n, frac)
	if frac < 0.999 {
		t.Fatalf("only %.4f of the power is the tone", frac)
	}
}

// A pre-1.3 speaker refusing Get All Capabilities gets Get Capabilities.
func TestOldSpeaker(t *testing.T) {
	_, src, _, spk := setup(t)
	spk.AV.Old = true
	st, err := src.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Delay(); ok {
		t.Fatal("delay reports from a speaker that didn't offer them")
	}
	play(t, st, tone(500*time.Millisecond), nil)
	if s := spk.Stats(); s.Underruns != 0 || s.Frames == 0 {
		t.Fatalf("speaker: %+v", s)
	}
}

// Remote control: volume, knob and buttons.
func TestRemoteControl(t *testing.T) {
	_, src, _, spk := setup(t)
	volumes := make(chan byte, 4)
	buttons := make(chan avrcp.Button, 4)
	src.OnVolume = func(_ *avdtp.Stream, v byte) { volumes <- v }
	src.OnButton = func(_ *avdtp.Stream, b avrcp.Button) { buttons <- b }
	st, err := src.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	wait := func(what string, ch <-chan byte) byte {
		t.Helper()
		select {
		case v := <-ch:
			return v
		case <-time.After(3 * time.Second):
			t.Fatalf("no %s", what)
		}
		return 0
	}
	if v := wait("volume at the start", volumes); v != 64 {
		t.Fatalf("volume at the start %d", v)
	}
	if v, err := src.SetVolume(st, 30); err != nil || v != 30 || spk.Volume() != 30 {
		t.Fatalf("set volume: %d %v (speaker %d)", v, err, spk.Volume())
	}
	spk.Knob(100)
	if v := wait("knob turned", volumes); v != 100 {
		t.Fatalf("knob: %d", v)
	}
	spk.Knob(90) // it keeps telling
	if v := wait("knob turned again", volumes); v != 90 {
		t.Fatalf("knob again: %d", v)
	}
	for _, b := range []avrcp.Button{avrcp.Pause, avrcp.Play, avrcp.Next} {
		if err := spk.Press(b); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-buttons:
			if got != b {
				t.Fatalf("pressed %v, heard %v", b, got)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%v not heard", b)
		}
	}
}

// The source asks for a short link supervision timeout.
func TestSupervisionTimeout(t *testing.T) {
	_, src, pc, _ := setup(t)
	src.Supervision = 5 * time.Second
	src.OnSupervision = func(a classic.Addr, err error) { t.Errorf("not set on %v: %v", a, err) }
	if _, err := src.Connect(speakerAddr); err != nil {
		t.Fatal(err)
	}
	if got := pc.Supervision(); got != 8000 {
		t.Fatalf("supervision %d slots, want 8000 (5 s)", got)
	}
}
