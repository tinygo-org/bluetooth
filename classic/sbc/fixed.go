// SPDX-License-Identifier: BSD-3-Clause

package sbc

import (
	"errors"
	"math"
)

// FixedEncoder is an Encoder in integers only, for CPUs without an FPU
// (Cortex-M0+).
//
// Window Q16, its sums kept in Q2, cosine matrix Q12, subband samples Q14;
// nothing exceeds 2^31.
type FixedEncoder struct {
	c       Config
	ch      int
	m       int
	proto   [80]int32     // the window, Q16
	cosines [8][8]int32   // the analysis matrix, folded (see fold), Q12
	x       [2][160]int16 // filter input, newest at pos; written twice so a window is contiguous
	pos     int           // where the newest block starts in x (counts down)
	sb      [16][2][8]int32
	sf      [2][8]int
	join    [8]bool
	bits    [2][8]int
	header  [2]byte
}

// The matrix's 2m columns pair up (equal or opposite), so folding them
// halves the multiplications. folded[:m] are the columns kept.
var (
	folded4 = [4]int{0, 1, 2, 5}
	folded  = [8]int{0, 1, 2, 3, 4, 9, 10, 11}
)

// fold folds y's 2m values into m.
func fold(m int, y *[16]int32) {
	if m == 4 {
		y[0], y[1], y[3] = y[0]+y[4], y[1]+y[3], y[5]-y[7]
		return
	}
	y[0], y[1], y[2], y[3] = y[0]+y[8], y[1]+y[7], y[2]+y[6], y[3]+y[5]
	y[5], y[6], y[7] = y[9]-y[15], y[10]-y[14], y[11]-y[13]
}

const (
	protoQ = 16
	yQ     = 2
	cosQ   = 12
	sbQ    = yQ + cosQ // subband samples
)

// NewFixedEncoder makes an encoder for frames as c describes.
func NewFixedEncoder(c Config) (*FixedEncoder, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	e := &FixedEncoder{c: c, ch: c.Channels(), m: c.Subbands}
	proto := proto8[:]
	if e.m == 4 {
		proto = proto4[:]
	}
	for i, p := range proto {
		e.proto[i] = int32(math.Round(p * (1 << protoQ)))
	}
	m := float64(e.m)
	for i := 0; i < e.m; i++ {
		cols := folded[:]
		if e.m == 4 {
			cols = folded4[:]
		}
		for j, k := range cols {
			v := math.Cos((float64(i) + 0.5) * (float64(k) - m/2) * math.Pi / m)
			e.cosines[i][j] = int32(math.Round(v * (1 << cosQ)))
		}
	}
	e.pos = len(e.x[0])/2 - 10*e.m
	blocks := (c.Blocks - 4) / 4
	sub := 0
	if e.m == 8 {
		sub = 1
	}
	e.header[0] = byte(rateIndex(c.SampleRate))<<6 | byte(blocks)<<4 | byte(c.Mode)<<2 | byte(c.Allocation)<<1 | byte(sub)
	e.header[1] = byte(c.Bitpool)
	return e, nil
}

// Config is the configuration the encoder was made with.
func (e *FixedEncoder) Config() Config { return e.c }

// Encode encodes one frame of interleaved pcm into out (FrameLen bytes).
func (e *FixedEncoder) Encode(pcm []int16, out []byte) (int, error) {
	if len(pcm) < e.c.FrameSamples()*e.ch {
		return 0, errors.New("sbc: not enough samples for a frame")
	}
	n := e.c.FrameLen()
	if len(out) < n {
		return 0, errors.New("sbc: output too short for a frame")
	}
	e.analyse(pcm)
	e.scale()
	allocate(e.c, &e.sf, &e.bits)
	e.pack(out[:n])
	return n, nil
}

// analyse runs the analysis filter bank (spec 12.5.1). The history is
// kept twice, so it wraps without a copy.
func (e *FixedEncoder) analyse(pcm []int16) {
	if e.m == 8 {
		e.analyse8(pcm)
		return
	}
	m, taps := e.m, 10*e.m
	half := len(e.x[0]) / 2
	var y [16]int32
	for blk := 0; blk < e.c.Blocks; blk++ {
		e.pos -= m
		if e.pos < 0 {
			e.pos += half
		}
		base := blk * m * e.ch
		for ch := 0; ch < e.ch; ch++ {
			buf := &e.x[ch]
			for i := 0; i < m; i++ {
				v := pcm[base+i*e.ch+ch]
				p := e.pos + m - 1 - i
				buf[p], buf[p+half] = v, v
			}
			x := buf[e.pos : e.pos+taps]
			for i := 0; i < 2*m; i++ {
				var s int32
				for k := i; k < taps; k += 2 * m {
					s += e.proto[k] * int32(x[k])
				}
				y[i] = (s + 1<<(protoQ-yQ-1)) >> (protoQ - yQ)
			}
			fold(m, &y)
			for i := 0; i < m; i++ {
				var s int32
				row := &e.cosines[i]
				for k := 0; k < m; k++ {
					s += row[k] * y[k]
				}
				e.sb[blk][ch][i] = s
			}
		}
	}
}

// fixedScaleFactor is scaleFactor for Q14.
func fixedScaleFactor(max int32) int {
	s := 0
	for s < 15 && max >= int32(2)<<(s+sbQ) {
		s++
	}
	return s
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// scale picks the scale factors and the joint stereo subbands.
func (e *FixedEncoder) scale() {
	blocks := e.c.Blocks
	for ch := 0; ch < e.ch; ch++ {
		for sb := 0; sb < e.m; sb++ {
			var max int32
			for blk := 0; blk < blocks; blk++ {
				if v := abs32(e.sb[blk][ch][sb]); v > max {
					max = v
				}
			}
			e.sf[ch][sb] = fixedScaleFactor(max)
		}
	}
	if e.c.Mode != JointStereo {
		return
	}
	// The last subband is never joined.
	for sb := 0; sb < e.m; sb++ {
		e.join[sb] = false
		if sb == e.m-1 {
			break
		}
		var maxM, maxS int32
		for blk := 0; blk < blocks; blk++ {
			l, r := e.sb[blk][0][sb], e.sb[blk][1][sb]
			if v := abs32((l + r) >> 1); v > maxM {
				maxM = v
			}
			if v := abs32((l - r) >> 1); v > maxS {
				maxS = v
			}
		}
		sfM, sfS := fixedScaleFactor(maxM), fixedScaleFactor(maxS)
		if sfM+sfS < e.sf[0][sb]+e.sf[1][sb] {
			e.join[sb] = true
			e.sf[0][sb], e.sf[1][sb] = sfM, sfS
			for blk := 0; blk < blocks; blk++ {
				l, r := e.sb[blk][0][sb], e.sb[blk][1][sb]
				e.sb[blk][0][sb], e.sb[blk][1][sb] = (l+r)>>1, (l-r)>>1
			}
		}
	}
}

// pack writes the frame.
func (e *FixedEncoder) pack(out []byte) {
	w := packSide(out, e.c, e.header, &e.join, &e.sf)
	// q = floor((v/scale+1)*levels/2) in 32 bits (no 64-bit multiply on
	// Cortex-M0+), from the top 16 bits of v+scale.
	type quant struct {
		bits   uint32
		levels uint32
		add    int32 // scale, in Q14
		shift  uint32
	}
	var qs [16]quant
	n := 0
	for ch := 0; ch < e.ch; ch++ {
		for sb := 0; sb < e.m; sb++ {
			b := e.bits[ch][sb]
			sh := uint32(e.sf[ch][sb] + 1 + sbQ)
			qs[ch*8+sb] = quant{bits: uint32(b), levels: 1<<uint32(b) - 1, add: 1 << sh, shift: sh - 15}
			if b > 0 {
				n++
			}
		}
	}
	// Bits gather in acc, MSB first.
	pos := w.pos >> 3 // the side info may end inside a byte
	acc, nacc := uint32(0), uint32(w.pos&7)
	if nacc > 0 {
		acc = uint32(out[pos] >> (8 - nacc))
	}
	for blk := 0; blk < e.c.Blocks; blk++ {
		for ch := 0; ch < e.ch; ch++ {
			row := &e.sb[blk][ch]
			for sb := 0; sb < e.m; sb++ {
				q := &qs[ch*8+sb]
				if q.bits == 0 {
					continue
				}
				u := row[sb] + q.add
				if u < 0 {
					u = 0
				}
				v := (uint32(u) >> q.shift) * q.levels >> 16
				if v > q.levels {
					v = q.levels
				}
				acc = acc<<q.bits | v
				nacc += q.bits
				for nacc >= 8 {
					nacc -= 8
					out[pos] = byte(acc >> nacc)
					pos++
				}
			}
		}
	}
	if nacc > 0 {
		out[pos] = byte(acc << (8 - nacc))
	}
}

// analyse8 is analyse unrolled for 8 subbands (faster on Cortex-M0+).
func (e *FixedEncoder) analyse8(pcm []int16) {
	const half = len(e.x[0]) / 2
	blocks, nch := e.c.Blocks, e.ch
	if len(pcm) < blocks*8*nch {
		return
	}
	p := &e.proto
	for blk := 0; blk < blocks; blk++ {
		e.pos -= 8
		if e.pos < 0 {
			e.pos += half
		}
		pos := e.pos
		in := pcm[blk*8*nch : (blk+1)*8*nch]
		for ch := 0; ch < nch; ch++ {
			buf := &e.x[ch]
			for i := 0; i < 8; i++ {
				v := in[i*nch+ch]
				buf[pos+7-i], buf[pos+7-i+half] = v, v
			}
			x := (*[80]int16)(buf[pos : pos+80])
			var y [16]int32
			for i := 0; i < 16; i++ {
				s := p[i]*int32(x[i]) + p[i+16]*int32(x[i+16]) + p[i+32]*int32(x[i+32]) +
					p[i+48]*int32(x[i+48]) + p[i+64]*int32(x[i+64])
				y[i] = (s + 1<<(protoQ-yQ-1)) >> (protoQ - yQ)
			}
			z0, z1, z2, z3, z4 := y[0]+y[8], y[1]+y[7], y[2]+y[6], y[3]+y[5], y[4]
			z5, z6, z7 := y[9]-y[15], y[10]-y[14], y[11]-y[13]
			sb := &e.sb[blk][ch]
			for i := 0; i < 8; i++ {
				c := &e.cosines[i]
				sb[i] = c[0]*z0 + c[1]*z1 + c[2]*z2 + c[3]*z3 + c[4]*z4 + c[5]*z5 + c[6]*z6 + c[7]*z7
			}
		}
	}
}
