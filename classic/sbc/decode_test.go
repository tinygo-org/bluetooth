// SPDX-License-Identifier: BSD-3-Clause

package sbc

import (
	"errors"
	"fmt"
	"math"
	"testing"
)

// decodeAll decodes frames, checking each has config c.
func decodeAll(t *testing.T, c Config, frames []byte) []int16 {
	t.Helper()
	d := NewDecoder()
	pcm := make([]int16, c.FrameSamples()*c.Channels())
	var out []int16
	for len(frames) > 0 {
		got, n, err := d.Decode(frames, pcm)
		if err != nil {
			t.Fatal(err)
		}
		if got != c {
			t.Fatalf("header says %+v, want %+v", got, c)
		}
		if n != c.FrameLen() {
			t.Fatalf("used %d bytes, want %d", n, c.FrameLen())
		}
		frames = frames[n:]
		out = append(out, pcm...)
	}
	return out
}

// snrAt is the SNR (dB) of got against want at a lag.
func snrAt(want, got []int16, ch, c, lag int) float64 {
	frames := min(len(want), len(got))/ch - lag
	var sig, noise float64
	for i := frames / 10; i < frames-frames/10; i++ {
		x := float64(want[i*ch+c])
		y := float64(got[(i+lag)*ch+c])
		sig += x * x
		noise += (y - x) * (y - x)
	}
	return 10 * math.Log10(sig/noise)
}

// twoTone is two tones per channel.
func twoTone(rate, frames, ch int) []int16 {
	pcm := make([]int16, frames*ch)
	for i := 0; i < frames; i++ {
		t := 2 * math.Pi * float64(i) / float64(rate)
		for c := 0; c < ch; c++ {
			f1, f2 := 440.0, 3000.0
			if c == 1 {
				f1, f2 = 1200, 5500
			}
			pcm[i*ch+c] = int16(9000*math.Sin(f1*t) + 6000*math.Sin(f2*t))
		}
	}
	return pcm
}

var (
	modeNames  = [4]string{"mono", "dual", "stereo", "joint"}
	allocNames = [2]string{"loudness", "snr"}
)

func TestDecodeRoundTrip(t *testing.T) {
	type tcase struct {
		c      Config
		signal string // "sine" or "two"
		minSNR float64
	}
	var cases []tcase
	for _, mode := range []Mode{Mono, DualChannel, Stereo, JointStereo} {
		for _, m := range []int{4, 8} {
			for _, blocks := range []int{4, 8, 12, 16} {
				for _, alloc := range []Allocation{Loudness, SNR} {
					// High, middle and low bitpools.
					hi, mid, lo := 53, 35, 12
					if mode == Mono || mode == DualChannel {
						hi, mid, lo = 31, 19, 8
					}
					if m == 4 {
						hi, mid, lo = hi*2/3, mid*2/3, lo*2/3
					}
					for _, bp := range []struct {
						pool int
						snr  float64
					}{{hi, 30}, {mid, 18}, {lo, 3}} {
						rate := [4]int{16000, 32000, 44100, 48000}[(int(mode)+blocks/4+m/4)%4]
						for _, sig := range []string{"sine", "two"} {
							cases = append(cases, tcase{Config{rate, mode, blocks, m, alloc, bp.pool}, sig, bp.snr})
						}
					}
				}
			}
		}
	}
	// A2DP's usual high quality.
	cases = append(cases,
		tcase{Config{44100, JointStereo, 16, 8, Loudness, 53}, "sine", 30},
		tcase{Config{44100, JointStereo, 16, 8, Loudness, 53}, "two", 30},
		tcase{Config{44100, Stereo, 16, 8, Loudness, 53}, "two", 30},
		tcase{Config{48000, JointStereo, 16, 8, Loudness, 51}, "two", 30},
		tcase{Config{44100, Stereo, 16, 8, SNR, 250}, "two", 60},
	)
	for _, tc := range cases {
		c := tc.c
		name := fmt.Sprintf("%s %d/%d %s %d %d %s", modeNames[c.Mode], c.Blocks, c.Subbands, allocNames[c.Allocation], c.Bitpool, c.SampleRate, tc.signal)
		t.Run(name, func(t *testing.T) {
			ch := c.Channels()
			// A second, whole frames.
			n := (c.SampleRate + c.FrameSamples() - 1) / c.FrameSamples() * c.FrameSamples()
			var pcm []int16
			if tc.signal == "two" {
				pcm = twoTone(c.SampleRate, n, ch)
			} else {
				pcm = tone(c.SampleRate, n, []float64{1000, 1000}[:ch]...)
			}
			got := decodeAll(t, c, encode(t, c, pcm))
			if len(got) != len(pcm) {
				t.Fatalf("decoded %d samples, want %d", len(got), len(pcm))
			}
			// The known filter bank delay, 9M+1 (a tone is periodic).
			for k := 0; k < ch; k++ {
				db := snrAt(pcm, got, ch, k, 9*c.Subbands+1)
				t.Logf("channel %d: SNR %.1f dB", k, db)
				if db < tc.minSNR {
					t.Errorf("channel %d: SNR %.1f dB, want at least %.0f", k, db, tc.minSNR)
				}
			}
		})
	}
}

// TestDecodeNoise checks every subband.
func TestDecodeNoise(t *testing.T) {
	for _, tc := range []struct {
		c      Config
		minSNR float64
	}{
		{Config{44100, JointStereo, 16, 8, Loudness, 53}, 12},
		{Config{44100, Stereo, 16, 4, SNR, 53}, 30},
		{Config{44100, Stereo, 16, 8, SNR, 250}, 60},
		{Config{44100, Stereo, 16, 4, SNR, 128}, 60},
	} {
		c := tc.c
		n := 44100 / c.FrameSamples() * c.FrameSamples()
		pcm := noise(n, 2)
		got := decodeAll(t, c, encode(t, c, pcm))
		for k := 0; k < 2; k++ {
			db, gain, lag := snr(pcm, got, 2, k)
			t.Logf("%d subbands, bitpool %d, channel %d: SNR %.1f dB, gain %.4f, delay %d", c.Subbands, c.Bitpool, k, db, gain, lag)
			if want := 9*c.Subbands + 1; lag != want {
				t.Errorf("delay %d samples, want %d", lag, want)
			}
			if db < tc.minSNR {
				t.Errorf("SNR %.1f dB on noise", db)
			}
		}
	}
}

// TestDecodeLikeFFmpeg compares the decoder with ffmpeg's.
func TestDecodeLikeFFmpeg(t *testing.T) {
	ffmpeg(t)
	for _, c := range []Config{
		{44100, JointStereo, 16, 8, Loudness, 53},
		{48000, Stereo, 8, 4, SNR, 40},
		{32000, DualChannel, 12, 8, Loudness, 24},
		{16000, Mono, 4, 4, SNR, 10},
	} {
		ch := c.Channels()
		n := 44100 / c.FrameSamples() * c.FrameSamples()
		// A full-scale square wave checks for overflow.
		pcm := append(noise(n, ch), square(n, ch)...)
		frames := encode(t, c, pcm)
		want, got := decode(t, frames), decodeAll(t, c, frames)
		if len(want) != len(got) {
			t.Fatalf("%+v: ffmpeg gave %d samples, we %d", c, len(want), len(got))
		}
		for k := 0; k < ch; k++ {
			var sig, diff, worst float64
			for i := k; i < len(got); i += ch {
				x, y := float64(want[i]), float64(got[i])
				sig += x * x
				diff += (x - y) * (x - y)
				worst = math.Max(worst, math.Abs(x-y))
			}
			db := 10 * math.Log10(sig/diff)
			t.Logf("%s %d/%d bitpool %d channel %d: %.1f dB from ffmpeg, at most %.0f apart", modeNames[c.Mode], c.Blocks, c.Subbands, c.Bitpool, k, db, worst)
			if db < 65 || worst > 64 {
				t.Errorf("%+v channel %d: only %.1f dB from ffmpeg", c, k, db)
			}
		}
	}
}

// square is a full-scale 300 Hz square wave.
func square(frames, ch int) []int16 {
	pcm := make([]int16, frames*ch)
	for i := range pcm {
		pcm[i] = 32767
		if i/ch/73%2 == 0 {
			pcm[i] = -32768
		}
	}
	return pcm
}

func TestDecodeErrors(t *testing.T) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	frame := encode(t, c, tone(44100, c.FrameSamples(), 1000, 3000))
	pcm := make([]int16, c.FrameSamples()*2)
	d := NewDecoder()
	if _, _, err := d.Decode(frame, pcm); err != nil {
		t.Fatal(err)
	}
	try := func(name string, f []byte, p []int16, want error) {
		t.Helper()
		if _, _, err := d.Decode(f, p); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: error %v, want %v", name, err, want)
		}
	}
	bad := func(i int, x byte) []byte {
		f := append([]byte(nil), frame...)
		f[i] ^= x
		return f
	}
	try("sync", bad(0, 0x01), pcm, ErrSync)
	try("CRC byte", bad(3, 0x10), pcm, ErrCRC)
	try("scale factor", bad(6, 0x04), pcm, ErrCRC)
	try("bitpool", bad(2, 0x01), pcm, ErrCRC)
	try("truncated", frame[:len(frame)-1], pcm, ErrShort)
	try("header only", frame[:3], pcm, ErrShort)
	try("empty", nil, pcm, ErrShort)
	try("short pcm", frame, pcm[:len(pcm)-1], ErrPCM)
	// A bitpool beyond what Validate allows, with a CRC to match.
	f := append([]byte(nil), frame...)
	f[2] = 1
	f[3] = crc8(f, 32+8+4*16)
	try("bitpool 1", f, pcm, nil)
}

func TestDecodeNoAllocs(t *testing.T) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	frame := encode(t, c, tone(44100, c.FrameSamples(), 1000, 3000))
	d := NewDecoder()
	pcm := make([]int16, c.FrameSamples()*2)
	if a := testing.AllocsPerRun(100, func() { _, _, _ = d.Decode(frame, pcm) }); a != 0 {
		t.Errorf("Decode allocates %.0f times per frame", a)
	}
}

func BenchmarkDecode(b *testing.B) {
	c := Config{44100, JointStereo, 16, 8, Loudness, 53}
	e, _ := NewEncoder(c)
	frame := make([]byte, c.FrameLen())
	_, _ = e.Encode(tone(44100, c.FrameSamples(), 1000, 3000), frame)
	d := NewDecoder()
	pcm := make([]int16, c.FrameSamples()*2)
	b.SetBytes(int64(len(pcm) * 2))
	for b.Loop() {
		_, _, _ = d.Decode(frame, pcm)
	}
}
