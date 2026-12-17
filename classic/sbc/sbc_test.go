// SPDX-License-Identifier: BSD-3-Clause

package sbc

import (
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// ffmpeg finds $FFMPEG or ffmpeg on the PATH; without it the test skips.
func ffmpeg(t *testing.T) string {
	t.Helper()
	if runtime.Compiler == "tinygo" {
		t.Skip("no ffmpeg under TinyGo")
	}
	path := os.Getenv("FFMPEG")
	if path == "" {
		path = "ffmpeg"
	}
	ff, err := exec.LookPath(path)
	if err != nil {
		t.Skip("ffmpeg not found (set FFMPEG to its path):", err)
	}
	return ff
}

func TestFrameLen(t *testing.T) {
	cases := []struct {
		c    Config
		want int
	}{
		{Config{44100, JointStereo, 16, 8, Loudness, 53}, 119},
		{Config{48000, JointStereo, 16, 8, Loudness, 51}, 115},
		{Config{44100, Stereo, 16, 8, Loudness, 53}, 118},
		{Config{44100, Mono, 16, 8, Loudness, 31}, 70},
		{Config{44100, DualChannel, 16, 8, Loudness, 31}, 136},
		{Config{16000, Mono, 4, 4, SNR, 2}, 7},
	}
	for _, tc := range cases {
		if got := tc.c.FrameLen(); got != tc.want {
			t.Errorf("%+v: FrameLen %d, want %d", tc.c, got, tc.want)
		}
	}
}

func TestValidate(t *testing.T) {
	bad := []Config{
		{22050, Mono, 16, 8, Loudness, 31},
		{44100, Mono, 10, 8, Loudness, 31},
		{44100, Mono, 16, 6, Loudness, 31},
		{44100, Mono, 16, 8, Loudness, 129},
		{44100, Stereo, 16, 8, Loudness, 1},
	}
	for _, c := range bad {
		if c.Validate() == nil {
			t.Errorf("%+v: no error", c)
		}
	}
	if err := (Config{44100, JointStereo, 16, 8, Loudness, 250}).Validate(); err != nil {
		t.Errorf("bitpool 250 in joint stereo: %v", err)
	}
}

// tone makes n frames of interleaved sine.
func tone(rate, frames int, freqs ...float64) []int16 {
	ch := len(freqs)
	pcm := make([]int16, frames*ch)
	for i := 0; i < frames; i++ {
		for c, f := range freqs {
			pcm[i*ch+c] = int16(12000 * math.Sin(2*math.Pi*f*float64(i)/float64(rate)))
		}
	}
	return pcm
}

type frameEncoder interface {
	Encode(pcm []int16, out []byte) (int, error)
}

// encoders are the encoders every round trip tests.
var encoders = []struct {
	name string
	new  func(Config) (frameEncoder, error)
}{
	{"float", func(c Config) (frameEncoder, error) { return NewEncoder(c) }},
	{"fixed", func(c Config) (frameEncoder, error) { return NewFixedEncoder(c) }},
}

// encode encodes all of pcm.
func encode(t *testing.T, c Config, pcm []int16) []byte {
	t.Helper()
	return encodeWith(t, encoders[0].new, c, pcm)
}

// encodeWith is encode with the encoder newEnc makes.
func encodeWith(t *testing.T, newEnc func(Config) (frameEncoder, error), c Config, pcm []int16) []byte {
	t.Helper()
	e, err := newEnc(c)
	if err != nil {
		t.Fatal(err)
	}
	step := c.FrameSamples() * c.Channels()
	frame := make([]byte, c.FrameLen())
	var out []byte
	for i := 0; i+step <= len(pcm); i += step {
		n, err := e.Encode(pcm[i:i+step], frame)
		if err != nil {
			t.Fatal(err)
		}
		if n != c.FrameLen() {
			t.Fatalf("wrote %d bytes, want %d", n, c.FrameLen())
		}
		out = append(out, frame[:n]...)
	}
	return out
}

// decode decodes SBC frames with ffmpeg.
func decode(t *testing.T, frames []byte) []int16 {
	t.Helper()
	ff := ffmpeg(t)
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.sbc"), filepath.Join(dir, "out.raw")
	if err := os.WriteFile(in, frames, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ff, "-v", "error", "-f", "sbc", "-i", in, "-f", "s16le", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, b)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	pcm := make([]int16, len(raw)/2)
	for i := range pcm {
		pcm[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
	}
	return pcm
}

// snr finds the best-matching delay and returns the SNR (dB) and gain.
func snr(want, got []int16, ch, c int) (db, gain float64, lag int) {
	frames := min(len(want), len(got)) / ch
	from, to := 2048, frames-2048
	best := math.Inf(-1)
	for l := 0; l < 1024; l++ {
		var sig, noise, xy, xx float64
		for i := from; i < to; i++ {
			x := float64(want[i*ch+c])
			y := float64(got[(i+l)*ch+c])
			sig += x * x
			noise += (y - x) * (y - x)
			xy += x * y
			xx += x * x
		}
		if d := 10 * math.Log10(sig/noise); d > best {
			best, gain, lag = d, xy/xx, l
		}
	}
	return best, gain, lag
}

// power is the strength of frequency f in channel c (Goertzel).
func power(pcm []int16, ch, c, rate int, f float64) float64 {
	w := 2 * math.Cos(2*math.Pi*f/float64(rate))
	var s1, s2 float64
	for i := c; i < len(pcm); i += ch {
		s := float64(pcm[i]) + w*s1 - s2
		s2, s1 = s1, s
	}
	return s1*s1 + s2*s2 - w*s1*s2
}

func TestRoundTrip(t *testing.T) {
	cases := []struct {
		name   string
		c      Config
		freqs  []float64
		minSNR float64
	}{
		{"js 16/8 loudness 53", Config{44100, JointStereo, 16, 8, Loudness, 53}, []float64{1000, 1000}, 30},
		{"js 16/8 two tones", Config{44100, JointStereo, 16, 8, Loudness, 53}, []float64{1000, 3150}, 30},
		{"stereo 16/8 snr 53", Config{44100, Stereo, 16, 8, SNR, 53}, []float64{1000, 3150}, 30},
		{"js 16/4 loudness 53", Config{44100, JointStereo, 16, 4, Loudness, 53}, []float64{1000, 3150}, 30},
		{"mono 16/8 loudness 31", Config{44100, Mono, 16, 8, Loudness, 31}, []float64{1000}, 30},
		{"dual 8/8 snr 31 48k", Config{48000, DualChannel, 8, 8, SNR, 31}, []float64{1000, 2500}, 30},
		{"js 12/8 48k 51", Config{48000, JointStereo, 12, 8, Loudness, 51}, []float64{440, 5000}, 30},
		{"mono 4/4 32k snr 16", Config{32000, Mono, 4, 4, SNR, 16}, []float64{700}, 20},
	}
	for _, enc := range encoders {
		for _, tc := range cases {
			t.Run(enc.name+" "+tc.name, func(t *testing.T) {
				c := tc.c
				ch := c.Channels()
				// Two seconds, whole frames.
				n := (2*c.SampleRate + c.FrameSamples() - 1) / c.FrameSamples() * c.FrameSamples()
				pcm := tone(c.SampleRate, n, tc.freqs...)
				frames := encodeWith(t, enc.new, c, pcm)
				got := decode(t, frames)
				if want := n / c.FrameSamples() * c.FrameSamples() * ch; len(got) != want {
					t.Fatalf("decoded %d samples, want %d", len(got), want)
				}
				for k := 0; k < ch; k++ {
					db, gain, lag := snr(pcm, got, ch, k)
					t.Logf("channel %d: SNR %.1f dB, gain %.4f, delay %d samples", k, db, gain, lag)
					if db < tc.minSNR {
						t.Errorf("channel %d: SNR %.1f dB, want at least %.0f", k, db, tc.minSNR)
					}
				}
				if ch == 2 && tc.freqs[0] != tc.freqs[1] {
					for k, f := range tc.freqs {
						own := power(got, ch, k, c.SampleRate, f)
						other := power(got, ch, 1-k, c.SampleRate, f)
						if own < 1000*other {
							t.Errorf("%.0f Hz leaks into the other channel: %.3g vs %.3g", f, own, other)
						}
					}
				}
			})
		}
	}
}

// ffmpeg drops frames with a bad CRC; check that it does.
func TestCRCChecked(t *testing.T) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	frames := encode(t, c, tone(44100, c.FrameSamples()*20, 1000, 3000))
	for i := 0; i < len(frames); i += c.FrameLen() {
		frames[i+3] ^= 1
	}
	ff := ffmpeg(t)
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.sbc"), filepath.Join(dir, "out.raw")
	if err := os.WriteFile(in, frames, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = exec.Command(ff, "-v", "quiet", "-f", "sbc", "-i", in, "-f", "s16le", out).Run()
	if raw, _ := os.ReadFile(out); len(raw) != 0 {
		t.Errorf("ffmpeg decoded %d bytes from frames with a wrong CRC", len(raw))
	}
}

// noise is pseudo-random audio weighted like music.
func noise(frames, ch int) []int16 {
	pcm := make([]int16, frames*ch)
	seed := uint32(1)
	var lp [2]float64
	for i := range pcm {
		seed = seed*1664525 + 1013904223
		v := float64(int32(seed)) / (1 << 31)
		c := i % ch
		lp[c] = 0.9*lp[c] + 0.1*v
		pcm[i] = int16(6000*v + 30000*lp[c])
	}
	return pcm
}

// Noise covers every subband and makes the delay unambiguous.
func TestNoiseDelay(t *testing.T) {
	// The hardest case: about 3.3 bits per sample at bitpool 53, 8 subbands.
	for _, tc := range []struct {
		c      Config
		minSNR float64
	}{
		{Config{44100, JointStereo, 16, 8, Loudness, 53}, 12},
		{Config{44100, Stereo, 16, 4, SNR, 53}, 30},
		{Config{44100, Stereo, 16, 8, SNR, 250}, 60},
		{Config{44100, Stereo, 16, 4, SNR, 128}, 60},
	} {
		for _, enc := range encoders {
			c := tc.c
			n := 44100 / c.FrameSamples() * c.FrameSamples()
			pcm := noise(n, 2)
			got := decode(t, encodeWith(t, enc.new, c, pcm))
			for k := 0; k < 2; k++ {
				db, gain, lag := snr(pcm, got, 2, k)
				t.Logf("%s, %d subbands, bitpool %d, channel %d: SNR %.1f dB, gain %.4f, delay %d", enc.name, c.Subbands, c.Bitpool, k, db, gain, lag)
				if want := 9*c.Subbands + 1; lag != want {
					t.Errorf("delay %d samples, want %d", lag, want)
				}
				if db < tc.minSNR {
					t.Errorf("%s: SNR %.1f dB on noise", enc.name, db)
				}
			}
		}
	}
}

func TestNoAllocs(t *testing.T) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	pcm := tone(44100, c.FrameSamples(), 1000, 3000)
	out := make([]byte, c.FrameLen())
	for _, enc := range encoders {
		e, _ := enc.new(c)
		if a := testing.AllocsPerRun(100, func() { _, _ = e.Encode(pcm, out) }); a != 0 {
			t.Errorf("%s: Encode allocates %.0f times per frame", enc.name, a)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	e, _ := NewEncoder(c)
	pcm := tone(44100, c.FrameSamples(), 1000, 3000)
	out := make([]byte, c.FrameLen())
	b.SetBytes(int64(len(pcm) * 2))
	for b.Loop() {
		_, _ = e.Encode(pcm, out)
	}
}

func BenchmarkFixedEncode(b *testing.B) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	e, _ := NewFixedEncoder(c)
	pcm := tone(44100, c.FrameSamples(), 1000, 3000)
	out := make([]byte, c.FrameLen())
	b.SetBytes(int64(len(pcm) * 2))
	for b.Loop() {
		_, _ = e.Encode(pcm, out)
	}
}
