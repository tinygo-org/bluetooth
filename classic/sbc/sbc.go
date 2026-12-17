// SPDX-License-Identifier: BSD-3-Clause

// Package sbc encodes and decodes SBC, A2DP's mandatory codec
// (A2DP specification, appendix B).
package sbc

import (
	"errors"
	"math"
)

// Mode is how the channels are coded.
type Mode int

// The channel modes, numbered as in the frame header.
const (
	Mono Mode = iota
	DualChannel
	Stereo
	JointStereo
)

// Allocation is how bits are shared between the subbands.
type Allocation int

// The allocation methods, numbered as in the frame header.
const (
	Loudness Allocation = iota
	SNR
)

// Config describes the frames.
type Config struct {
	SampleRate int // 16000, 32000, 44100 or 48000
	Mode       Mode
	Blocks     int // 4, 8, 12 or 16
	Subbands   int // 4 or 8
	Allocation Allocation
	Bitpool    int
}

// Channels is the number of audio channels: 1 for Mono, else 2.
func (c Config) Channels() int {
	if c.Mode == Mono {
		return 1
	}
	return 2
}

// FrameSamples is the number of samples per channel in one frame.
func (c Config) FrameSamples() int { return c.Blocks * c.Subbands }

// FrameLen is the length of one frame in bytes.
func (c Config) FrameLen() int {
	n := 4 + 4*c.Subbands*c.Channels()/8
	switch c.Mode {
	case Mono, DualChannel:
		n += (c.Blocks*c.Channels()*c.Bitpool + 7) / 8
	case Stereo:
		n += (c.Blocks*c.Bitpool + 7) / 8
	case JointStereo:
		n += (c.Subbands + c.Blocks*c.Bitpool + 7) / 8
	}
	return n
}

// Validate reports whether the configuration is one SBC allows.
func (c Config) Validate() error {
	if rateIndex(c.SampleRate) < 0 {
		return errors.New("sbc: sample rate must be 16000, 32000, 44100 or 48000")
	}
	if c.Mode < Mono || c.Mode > JointStereo {
		return errors.New("sbc: unknown channel mode")
	}
	if c.Blocks != 4 && c.Blocks != 8 && c.Blocks != 12 && c.Blocks != 16 {
		return errors.New("sbc: blocks must be 4, 8, 12 or 16")
	}
	if c.Subbands != 4 && c.Subbands != 8 {
		return errors.New("sbc: subbands must be 4 or 8")
	}
	if c.Allocation != Loudness && c.Allocation != SNR {
		return errors.New("sbc: unknown allocation method")
	}
	max := 16 * c.Subbands
	if c.Mode == Stereo || c.Mode == JointStereo {
		max = 32 * c.Subbands
	}
	if c.Bitpool < 2 || c.Bitpool > max {
		return errors.New("sbc: bitpool out of range")
	}
	return nil
}

func rateIndex(r int) int {
	switch r {
	case 16000:
		return 0
	case 32000:
		return 1
	case 44100:
		return 2
	case 48000:
		return 3
	}
	return -1
}

// Encoder encodes one stream frame by frame.
type Encoder struct {
	c       Config
	ch      int
	m       int
	proto   []float64         // the prototype filter, 10*m taps
	cosines [8][16]float64    // the analysis matrix
	x       [2][80]float64    // filter input history, newest first
	sb      [16][2][8]float64 // subband samples of the frame: block, channel, subband
	sf      [2][8]int         // scale factors
	join    [8]bool           // subbands coded as mid/side
	bits    [2][8]int         // bits per sample
	header  [2]byte
}

// NewEncoder makes an encoder for frames as c describes.
func NewEncoder(c Config) (*Encoder, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	e := &Encoder{c: c, ch: c.Channels(), m: c.Subbands}
	e.proto = proto8[:]
	if e.m == 4 {
		e.proto = proto4[:]
	}
	m := float64(e.m)
	for i := 0; i < e.m; i++ {
		for k := 0; k < 2*e.m; k++ {
			e.cosines[i][k] = math.Cos((float64(i) + 0.5) * (float64(k) - m/2) * math.Pi / m)
		}
	}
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
func (e *Encoder) Config() Config { return e.c }

// Encode encodes one frame of interleaved pcm into out (FrameLen bytes).
func (e *Encoder) Encode(pcm []int16, out []byte) (int, error) {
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

// analyse runs the analysis filter bank (spec 12.5.1).
func (e *Encoder) analyse(pcm []int16) {
	m, taps := e.m, 10*e.m
	var y [16]float64
	for blk := 0; blk < e.c.Blocks; blk++ {
		for ch := 0; ch < e.ch; ch++ {
			x := e.x[ch][:taps]
			copy(x[m:], x[:taps-m])
			// Newest first.
			base := blk * m * e.ch
			for i := 0; i < m; i++ {
				x[m-1-i] = float64(pcm[base+i*e.ch+ch])
			}
			for i := 0; i < 2*m; i++ {
				var s float64
				for j := 0; j < 5; j++ {
					k := i + j*2*m
					s += e.proto[k] * x[k]
				}
				y[i] = s
			}
			for i := 0; i < m; i++ {
				var s float64
				row := &e.cosines[i]
				for k := 0; k < 2*m; k++ {
					s += row[k] * y[k]
				}
				e.sb[blk][ch][i] = s
			}
		}
	}
}

// scaleFactor is the smallest s with every |v| below 2^(s+1), at most 15.
func scaleFactor(max float64) int {
	s := 0
	for s < 15 && max >= float64(int(2)<<s) {
		s++
	}
	return s
}

// scale picks the scale factors and the joint stereo subbands.
func (e *Encoder) scale() {
	blocks := e.c.Blocks
	for ch := 0; ch < e.ch; ch++ {
		for sb := 0; sb < e.m; sb++ {
			var max float64
			for blk := 0; blk < blocks; blk++ {
				if v := math.Abs(e.sb[blk][ch][sb]); v > max {
					max = v
				}
			}
			e.sf[ch][sb] = scaleFactor(max)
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
		var maxM, maxS float64
		for blk := 0; blk < blocks; blk++ {
			l, r := e.sb[blk][0][sb], e.sb[blk][1][sb]
			if v := math.Abs((l + r) / 2); v > maxM {
				maxM = v
			}
			if v := math.Abs((l - r) / 2); v > maxS {
				maxS = v
			}
		}
		sfM, sfS := scaleFactor(maxM), scaleFactor(maxS)
		if sfM+sfS < e.sf[0][sb]+e.sf[1][sb] {
			e.join[sb] = true
			e.sf[0][sb], e.sf[1][sb] = sfM, sfS
			for blk := 0; blk < blocks; blk++ {
				l, r := e.sb[blk][0][sb], e.sb[blk][1][sb]
				e.sb[blk][0][sb], e.sb[blk][1][sb] = (l+r)/2, (l-r)/2
			}
		}
	}
}

// Loudness offsets (spec 12.6.3) by sample rate and subband.
var (
	offset4 = [4][4]int{
		{-1, 0, 0, 0},
		{-2, 0, 0, 1},
		{-2, 0, 0, 1},
		{-2, 0, 0, 1},
	}
	offset8 = [4][8]int{
		{-2, 0, 0, 0, 0, 0, 0, 1},
		{-3, 0, 0, 0, 0, 0, 1, 2},
		{-4, 0, 0, 0, 0, 0, 1, 2},
		{-4, 0, 0, 0, 0, 0, 1, 2},
	}
)

// allocate shares the bitpool between the subbands (spec 12.6.3).
func allocate(c Config, sf, bits *[2][8]int) {
	if c.Mode == Mono || c.Mode == DualChannel {
		for ch := 0; ch < c.Channels(); ch++ {
			allocateFor(c, sf, bits, ch, ch+1)
		}
		return
	}
	allocateFor(c, sf, bits, 0, 2)
}

// allocateFor allocates the bitpool to channels from..to-1.
func allocateFor(c Config, sf, bits *[2][8]int, from, to int) {
	m, pool := c.Subbands, c.Bitpool
	ri := rateIndex(c.SampleRate)
	var need [2][8]int
	maxNeed := 0
	for ch := from; ch < to; ch++ {
		for sb := 0; sb < m; sb++ {
			n := sf[ch][sb]
			if c.Allocation == Loudness {
				if n == 0 {
					n = -5
				} else {
					var off int
					if m == 4 {
						off = offset4[ri][sb]
					} else {
						off = offset8[ri][sb]
					}
					n -= off
					if n > 0 {
						n /= 2
					}
				}
			}
			need[ch][sb] = n
			if n > maxNeed {
				maxNeed = n
			}
		}
	}

	bitcount, slicecount := 0, 0
	slice := maxNeed + 1
	for {
		slice--
		bitcount += slicecount
		slicecount = 0
		for ch := from; ch < to; ch++ {
			for sb := 0; sb < m; sb++ {
				n := need[ch][sb]
				if n > slice+1 && n < slice+16 {
					slicecount++
				} else if n == slice+1 {
					slicecount += 2
				}
			}
		}
		if bitcount+slicecount >= pool {
			break
		}
	}
	if bitcount+slicecount == pool {
		bitcount += slicecount
		slice--
	}

	for ch := from; ch < to; ch++ {
		for sb := 0; sb < m; sb++ {
			n := need[ch][sb]
			if n < slice+2 {
				bits[ch][sb] = 0
			} else {
				bits[ch][sb] = min(n-slice, 16)
			}
		}
	}

	// Hand out the rest. No closure: TinyGo would heap-allocate it.
	n := uint(to - from - 1)
	for i := 0; bitcount < pool && i < m<<n; i++ {
		ch, sb := from+i&int(n), i>>n
		b := bits[ch][sb]
		if b >= 2 && b < 16 {
			bits[ch][sb]++
			bitcount++
		} else if need[ch][sb] == slice+1 && pool > bitcount+1 {
			bits[ch][sb] = 2
			bitcount += 2
		}
	}
	for i := 0; bitcount < pool && i < m<<n; i++ {
		ch, sb := from+i&int(n), i>>n
		if bits[ch][sb] < 16 {
			bits[ch][sb]++
			bitcount++
		}
	}
}

// bitWriter writes bits into a byte slice, most significant first.
type bitWriter struct {
	b   []byte
	pos int // in bits
}

func (w *bitWriter) put(v uint32, n int) {
	// out is cleared first, so bits are ORed in.
	for n > 0 {
		free := 8 - w.pos&7
		k := min(free, n)
		n -= k
		bits := byte(v>>uint(n)) & (1<<uint(k) - 1)
		w.b[w.pos>>3] |= bits << uint(free-k)
		w.pos += k
	}
}

// pack writes the frame.
func (e *Encoder) pack(out []byte) {
	w := packSide(out, e.c, e.header, &e.join, &e.sf)
	for blk := 0; blk < e.c.Blocks; blk++ {
		for ch := 0; ch < e.ch; ch++ {
			for sb := 0; sb < e.m; sb++ {
				b := e.bits[ch][sb]
				if b == 0 {
					continue
				}
				levels := float64(int(1)<<uint(b) - 1)
				scale := float64(int(2) << uint(e.sf[ch][sb]))
				q := int(math.Floor((e.sb[blk][ch][sb]/scale + 1) * levels / 2))
				if q < 0 {
					q = 0
				} else if q > int(levels) {
					q = int(levels)
				}
				w.put(uint32(q), b)
			}
		}
	}
}

// packSide clears out and writes header, CRC, join bits and scale factors.
func packSide(out []byte, c Config, header [2]byte, join *[8]bool, sf *[2][8]int) bitWriter {
	for i := range out {
		out[i] = 0
	}
	out[0] = 0x9C
	out[1], out[2] = header[0], header[1]
	w := bitWriter{b: out, pos: 32}
	if c.Mode == JointStereo {
		for sb := 0; sb < c.Subbands; sb++ {
			var j uint32
			if join[sb] {
				j = 1
			}
			w.put(j, 1)
		}
	}
	for ch := 0; ch < c.Channels(); ch++ {
		for sb := 0; sb < c.Subbands; sb++ {
			w.put(uint32(sf[ch][sb]), 4)
		}
	}
	out[3] = crc8(out, w.pos)
	return w
}

// crc8 is the frame CRC (x^8+x^4+x^3+x^2+1, init 0x0F) over bytes 1-2
// and bits 32..end.
func crc8(f []byte, end int) byte {
	crc := byte(0x0F)
	bit := func(v byte) {
		top := crc>>7 ^ v
		crc <<= 1
		if top&1 != 0 {
			crc ^= 0x1D
		}
	}
	for _, b := range f[1:3] {
		for i := 7; i >= 0; i-- {
			bit(b >> uint(i) & 1)
		}
	}
	for p := 32; p < end; p++ {
		bit(f[p>>3] >> uint(7-p&7) & 1)
	}
	return crc
}
