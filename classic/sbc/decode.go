// SPDX-License-Identifier: BSD-3-Clause

package sbc

import (
	"errors"
	"math"
)

// The errors Decode returns for a frame it cannot take.
var (
	ErrSync  = errors.New("sbc: no sync word")
	ErrCRC   = errors.New("sbc: CRC mismatch")
	ErrShort = errors.New("sbc: frame too short")
	ErrPCM   = errors.New("sbc: pcm too short for a frame")
)

// Integers only: matrixing Q13 (V in Q1), window Q12 (samples in Q13).
const (
	cosBits = 13
	vBits   = 1
	winBits = 12
)

var (
	// synthCos holds cos((i+0.5)*a*pi/M); index 0 for 4 subbands, 1 for 8.
	synthCos = makeSynthCos()
	// Synthesis windows: the prototype times -M.
	win4 = makeWindow(proto4[:])
	win8 = makeWindow(proto8[:])
	// recip holds 2^29/(2^b-1), to avoid dividing.
	recip = makeRecip()
)

func makeSynthCos() (t [2][8][8]int16) {
	for k, m := range [2]int{4, 8} {
		for a := 0; a < m; a++ {
			for i := 0; i < m; i++ {
				c := math.Cos((float64(i) + 0.5) * float64(a) * math.Pi / float64(m))
				t[k][a][i] = int16(math.Round(c * (1 << cosBits)))
			}
		}
	}
	return t
}

func makeWindow(proto []float64) (w [80]int16) {
	m := float64(len(proto) / 10)
	for i, p := range proto {
		w[i] = int16(math.Round(-p * m * (1 << winBits)))
	}
	return w
}

func makeRecip() (r [17]int32) {
	for b := 1; b <= 16; b++ {
		r[b] = int32(math.Round((1 << 29) / float64(int(1)<<uint(b)-1)))
	}
	return r
}

// Decoder decodes one stream frame by frame.
type Decoder struct {
	sf   [2][8]int
	bits [2][8]int
	join [8]bool
	s    [2][8]int32      // one block's subband samples
	v    [2][10][16]int32 // the last ten blocks' V, by channel
	pos  int              // where the newest block is in v
	m    int              // subbands and channels of the last frame,
	ch   int              // to clear the history when they change
}

// NewDecoder makes a decoder.
func NewDecoder() *Decoder { return &Decoder{} }

// bitReader reads bits from a byte slice, most significant first.
type bitReader struct {
	b   []byte
	pos int // in bits
}

// get reads n bits (1-16); zeros past the end.
func (r *bitReader) get(n int) uint32 {
	i := r.pos >> 3
	r.pos += n
	if i >= len(r.b) {
		return 0
	}
	// Three bytes hold 16 bits at any offset.
	w := uint32(r.b[i]) << 24
	if i+1 < len(r.b) {
		w |= uint32(r.b[i+1]) << 16
	}
	if i+2 < len(r.b) {
		w |= uint32(r.b[i+2]) << 8
	}
	return w << uint((r.pos-n)&7) >> uint(32-n)
}

// header reads the configuration from a frame's first three bytes.
func header(f []byte) Config {
	return Config{
		SampleRate: [4]int{16000, 32000, 44100, 48000}[f[1]>>6],
		Blocks:     4 * (int(f[1]>>4&3) + 1),
		Mode:       Mode(f[1] >> 2 & 3),
		Allocation: Allocation(f[1] >> 1 & 1),
		Subbands:   4 * (int(f[1]&1) + 1),
		Bitpool:    int(f[2]),
	}
}

// Decode decodes one frame into interleaved pcm and returns its config
// and length.
func (d *Decoder) Decode(frame []byte, pcm []int16) (Config, int, error) {
	if len(frame) < 4 {
		return Config{}, 0, ErrShort
	}
	if frame[0] != 0x9C {
		return Config{}, 0, ErrSync
	}
	c := header(frame)
	if err := c.Validate(); err != nil {
		return c, 0, err
	}
	n := c.FrameLen()
	if len(frame) < n {
		return c, 0, ErrShort
	}
	m, chs := c.Subbands, c.Channels()
	if len(pcm) < c.FrameSamples()*chs {
		return c, 0, ErrPCM
	}
	f := frame[:n]

	r := bitReader{b: f, pos: 32}
	if c.Mode == JointStereo {
		for sb := 0; sb < m; sb++ {
			d.join[sb] = r.get(1) != 0
		}
		// The last subband is never joined.
		d.join[m-1] = false
	}
	for ch := 0; ch < chs; ch++ {
		for sb := 0; sb < m; sb++ {
			d.sf[ch][sb] = int(r.get(4))
		}
	}
	if crc8(f, r.pos) != f[3] {
		return c, 0, ErrCRC
	}
	allocate(c, &d.sf, &d.bits)

	if m != d.m || chs != d.ch {
		d.v = [2][10][16]int32{}
		d.m, d.ch = m, chs
	}
	for blk := 0; blk < c.Blocks; blk++ {
		for ch := 0; ch < chs; ch++ {
			for sb := 0; sb < m; sb++ {
				d.s[ch][sb] = dequantize(&r, d.bits[ch][sb], d.sf[ch][sb])
			}
		}
		if c.Mode == JointStereo {
			for sb := 0; sb < m; sb++ {
				if d.join[sb] {
					mid, side := d.s[0][sb], d.s[1][sb]
					d.s[0][sb], d.s[1][sb] = mid+side, mid-side
				}
			}
		}
		if d.pos == 0 {
			d.pos = 10
		}
		d.pos--
		out := pcm[blk*m*chs:]
		for ch := 0; ch < chs; ch++ {
			d.synthesize(ch, m, out[ch:], chs)
		}
	}
	return c, n, nil
}

// dequantize reads one b-bit sample: scale*((2q+1)/levels-1).
func dequantize(r *bitReader, b, sf int) int32 {
	if b == 0 {
		return 0
	}
	q := int32(r.get(b))
	levels := int32(1)<<uint(b) - 1
	// In Q29 this is within ±2^30, so it fits.
	x := (2*q + 1 - levels) * recip[b]
	shift := uint(28 - sf)
	return (x + 1<<(shift-1)) >> shift
}

// synthesize runs the synthesis filter bank (spec 12.6.4) for one block.
func (d *Decoder) synthesize(ch, m int, out []int16, stride int) {
	s := &d.s[ch]
	tab := &synthCos[m>>3]

	// Matrixing by symmetry: c[M]=0, c[2M-a]=-c[a].
	var c [8]int32
	for a := 0; a < m; a++ {
		row := &tab[a]
		var acc int32
		for i := 0; i < m; i++ {
			acc += int32(row[i]) * s[i]
		}
		c[a] = (acc + 1<<(cosBits-vBits-1)) >> (cosBits - vBits)
	}
	v := &d.v[ch][d.pos]
	h := m / 2
	for k := 0; k < h; k++ { // a from M/2 to M-1
		v[k] = c[k+h]
	}
	v[h] = 0                        // a = M
	for k := h + 1; k <= h+m; k++ { // a from M+1 to 2M
		v[k] = -c[2*m-k-h]
	}
	for k := h + m + 1; k < 2*m; k++ { // a from 2M+1 to 5M/2-1
		v[k] = -c[k+h-2*m]
	}

	// Windowing: ten taps, one per past block.
	win := win8[:]
	if m == 4 {
		win = win4[:40]
	}
	var x [8]int32
	p := d.pos
	for i := 0; i < 10; i++ {
		blk := d.v[ch][p][(i&1)*m:]
		w := win[i*m : i*m+m]
		for j := range w {
			x[j] += int32(w[j]) * blk[j]
		}
		if p++; p == 10 {
			p = 0
		}
	}
	const shift = vBits + winBits
	for j := 0; j < m; j++ {
		y := (x[j] + 1<<(shift-1)) >> shift
		if y > 32767 {
			y = 32767
		} else if y < -32768 {
			y = -32768
		}
		out[j*stride] = int16(y)
	}
}
