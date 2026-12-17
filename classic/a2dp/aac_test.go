// SPDX-License-Identifier: BSD-3-Clause

package a2dp_test

import (
	"bytes"
	"math/rand"
	"testing"
	"time"

	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/sim/speaker"
)

// AAC only when asked for and taken; SBC otherwise.
func TestAACChoice(t *testing.T) {
	for _, c := range []struct {
		name    string
		aacSpk  bool
		aacSrc  bool
		wantAAC bool
	}{
		{"AAC speaker, AAC asked", true, true, true},
		{"AAC speaker, not asked", true, false, false},
		{"SBC speaker, AAC asked", false, true, false},
		{"SBC speaker, not asked", false, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			newSpeaker := speaker.New
			if c.aacSpk {
				newSpeaker = speaker.NewAAC
			}
			_, src, _, spk := setupWith(t, newSpeaker)
			src.AAC = c.aacSrc
			st, err := src.Connect(speakerAddr)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if !c.wantAAC {
				if err := st.SendAAC([]byte{1}, 0); err == nil {
					t.Fatal("AAC sent on an SBC stream")
				}
			}
			if c.wantAAC {
				want := avdtp.AAC{ObjectTypes: avdtp.AACMPEG2LC, Freqs: avdtp.AACFreq44100, Channels: avdtp.AACStereo, Bitrate: 256000}
				if st.Codec != avdtp.CodecAAC || st.AAC != want || st.Endpoint() != src.EPAAC {
					t.Fatalf("stream %d %+v", st.Codec, st.AAC)
				}
			} else if st.Codec != avdtp.CodecSBC || st.Config.Freqs != avdtp.Freq44100 || st.Endpoint() != src.EP {
				t.Fatalf("stream %d %+v", st.Codec, st.Config)
			}
			time.Sleep(50 * time.Millisecond)
			if s := spk.Stats(); s.Streams != 1 || s.Codec != st.Codec {
				t.Fatalf("speaker %+v", s)
			}
			if d, ok := st.Delay(); !ok || d != 150*time.Millisecond {
				t.Fatalf("delay report %v %v", d, ok)
			}
		})
	}
}

// AAC frames arrive whole, in order and in time, big ones in pieces.
func TestPlayAAC(t *testing.T) {
	_, src, pc, spk := setupWith(t, speaker.NewAAC)
	src.AAC = true
	st, err := src.Connect(speakerAddr)
	if err != nil {
		t.Fatal(err)
	}
	room := st.MediaRoomAAC()
	if room != st.MTU()-12 || room < 100 {
		t.Fatalf("room %d, MTU %d", room, st.MTU())
	}
	// 2 s at about 256 kbit/s; every eighth frame spans packets.
	rnd := rand.New(rand.NewSource(1))
	var sent [][]byte
	start := time.Now()
	var ts uint32
	for i := 0; ts < 2*44100; i++ {
		n := 600 + rnd.Intn(300)
		switch {
		case i == 3:
			n = room
		case i == 4:
			n = room + 1
		case i%8 == 7:
			n = room*2 + rnd.Intn(room)
		}
		el := make([]byte, n)
		rnd.Read(el)
		due := start.Add(time.Duration(ts)*time.Second/44100 - 50*time.Millisecond)
		time.Sleep(time.Until(due))
		if err := st.SendAAC(el, ts); err != nil {
			t.Fatalf("frame %d (%d bytes): %v", i, n, err)
		}
		sent = append(sent, el)
		ts += 1024
	}
	time.Sleep(200 * time.Millisecond)

	got := spk.AAC()
	s := spk.Stats()
	t.Logf("%d frames sent; %+v; MTU %d", len(sent), s, st.MTU())
	if len(got) != len(sent) || s.Frames != len(sent) {
		t.Fatalf("got %d frames (counted %d), sent %d", len(got), s.Frames, len(sent))
	}
	for i := range sent {
		if !bytes.Equal(got[i], sent[i]) {
			t.Fatalf("frame %d: %d bytes, sent %d", i, len(got[i]), len(sent[i]))
		}
	}
	if s.Lost != 0 || s.Underruns != 0 || !s.Started || s.Packets <= len(sent) {
		t.Fatalf("speaker %+v", s)
	}
	if pc.Overrun != 0 {
		t.Fatalf("%d ACL packets over the controller's buffers", pc.Overrun)
	}
	// Played a second apart, the first after the 150 ms buffer.
	at0, ok0 := spk.Heard(0)
	at1, ok1 := spk.Heard(time.Second)
	if !ok0 || !ok1 {
		t.Fatal("not heard")
	}
	if d := at1.Sub(at0); d != time.Second {
		t.Fatalf("a second apart: %v", d)
	}
	if d := at0.Sub(start); d < 50*time.Millisecond || d > 250*time.Millisecond {
		t.Fatalf("first heard %v after the start", d)
	}
	st.Close()
}
