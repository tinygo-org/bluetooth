// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import (
	"bytes"
	"testing"
)

func TestAACBytes(t *testing.T) {
	// MPEG-2/4 AAC LC, 44.1/48 kHz, mono/stereo, VBR, up to 320 kbit/s.
	b := []byte{0xC0, 0x01, 0x8C, 0x84, 0xE2, 0x00}
	c := ParseAAC(b)
	want := AAC{ObjectTypes: AACMPEG2LC | AACMPEG4LC, Freqs: AACFreq44100 | AACFreq48000,
		Channels: AACMono | AACStereo, VBR: true, Bitrate: 320000}
	if c != want {
		t.Fatalf("parsed %+v, want %+v", c, want)
	}
	if got := c.Bytes(); !bytes.Equal(got, b) {
		t.Fatalf("bytes % x, want % x", got, b)
	}
	// 8000 Hz is octet 1's top bit, 96000 octet 2's fourth; bitrate is 23 bits.
	all := AAC{ObjectTypes: 0xF0, Freqs: 0xFFF, Channels: 0x0C, Bitrate: 1<<23 - 1}
	if got := all.Bytes(); !bytes.Equal(got, []byte{0xF0, 0xFF, 0xFC, 0x7F, 0xFF, 0xFF}) {
		t.Fatalf("everything: % x", got)
	}
	if got := (AAC{Freqs: AACFreq8000}).Bytes(); got[1] != 0x80 || got[2] != 0 {
		t.Fatalf("8000 Hz: % x", got)
	}
	if got := (AAC{Freqs: AACFreq96000}).Bytes(); got[1] != 0 || got[2] != 0x10 {
		t.Fatalf("96000 Hz: % x", got)
	}
	if r := (AAC{Freqs: AACFreq44100}).SampleRate(); r != 44100 {
		t.Fatalf("rate %d", r)
	}
	if r := (AAC{Freqs: AACFreq8000}).SampleRate(); r != 8000 {
		t.Fatalf("rate %d", r)
	}

	// In capabilities, as the media codec category.
	caps := Caps{Codec: CodecAAC, AAC: &want, DelayReporting: true}
	p, ok, bad := parseCaps(caps.bytes(true))
	if !ok || bad != 0 || p.Codec != CodecAAC || p.AAC == nil || *p.AAC != want || !p.DelayReporting {
		t.Fatalf("caps %+v %v %v", p, ok, bad)
	}
}

func TestChooseAAC(t *testing.T) {
	speaker := AAC{ObjectTypes: AACMPEG2LC | AACMPEG4LC, Freqs: AACFreq44100 | AACFreq48000, Channels: AACMono | AACStereo, VBR: true, Bitrate: 320000}
	c, err := ChooseAAC(speaker, AACBitrate)
	want := AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq44100, Channels: AACStereo, Bitrate: AACBitrate}
	if err != nil || c != want || !c.within(speaker) {
		t.Fatalf("%+v %v", c, err)
	}
	// MPEG-4 LC only, a low top bitrate.
	speaker.ObjectTypes, speaker.Bitrate = AACMPEG4LC, 128000
	if c, err := ChooseAAC(speaker, AACBitrate); err != nil || c.ObjectTypes != AACMPEG4LC || c.Bitrate != 128000 {
		t.Fatalf("MPEG-4: %+v %v", c, err)
	}
	// No top bitrate said.
	speaker.Bitrate = 0
	if c, _ := ChooseAAC(speaker, AACBitrate); c.Bitrate != AACBitrate {
		t.Fatalf("bitrate 0: %+v", c)
	}
	// No 44.1 kHz, no LC.
	if _, err := ChooseAAC(AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq48000, Channels: AACStereo}, AACBitrate); err == nil {
		t.Fatal("48 kHz only taken")
	}
	if _, err := ChooseAAC(AAC{ObjectTypes: AACMPEG4LTP, Freqs: AACFreq44100, Channels: AACStereo}, AACBitrate); err == nil {
		t.Fatal("LTP only taken")
	}
	// Over the top bitrate, or two rates: refused.
	if (AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq44100, Channels: AACStereo, Bitrate: 400000}).within(sinkCaps()) {
		t.Fatal("over the top bitrate")
	}
	if (AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq44100 | AACFreq48000, Channels: AACStereo}).within(sinkCaps()) {
		t.Fatal("two rates")
	}
}

func sinkCaps() AAC {
	return AAC{ObjectTypes: AACMPEG2LC, Freqs: AACFreq44100, Channels: AACStereo, Bitrate: 320000}
}
