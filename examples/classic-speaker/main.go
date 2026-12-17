//go:build tinygo

// This example plays a tone on a Bluetooth speaker with A2DP. Set speakerAddr
// to the address of your speaker, and put the speaker in pairing mode.
package main

import (
	"math"
	"time"

	"tinygo.org/x/bluetooth"
	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/sbc"
)

// speakerAddr is the address of your speaker.
var speakerAddr = "00:11:22:33:44:55"

const toneHz = 440

var adapter = bluetooth.DefaultAdapter

func main() {
	time.Sleep(2 * time.Second) // time to open the serial console
	addr, err := classic.ParseAddr(speakerAddr)
	must("parse speakerAddr", err)

	must("enable adapter", adapter.Enable())
	host := adapter.Classic(classic.MemKeys{}) // pairings stay in memory only
	host.Name = "TinyGo speaker source"
	src := a2dp.NewSource(host)
	must("start classic", host.Init())
	println("bluetooth classic up:", host.Addr().String())

	for {
		println("connecting to", addr.String())
		st, err := src.Connect(addr) // pairs the first time
		if err != nil {
			println("failed:", err.Error())
			time.Sleep(5 * time.Second)
			continue
		}
		if err := play(st); err != nil {
			println("stream ended:", err.Error())
		}
		st.Close()
		time.Sleep(2 * time.Second)
	}
}

// play sends a tone loop, encoded once, in real time.
func play(st *avdtp.Stream) error {
	cfg := st.Config.Codec(a2dp.MaxBitpool)
	loop, err := toneLoop(cfg, 25)
	if err != nil {
		return err
	}
	fl, fs := cfg.FrameLen(), cfg.FrameSamples()
	frames := len(loop) / fl
	per := min(st.MediaRoom()/fl, 15) // frames in a packet
	pkt := make([]byte, per*fl)
	lead := 50 * time.Millisecond
	start := time.Now().Add(lead)
	var ts uint32 // in samples
	for f := 0; ; {
		for i := 0; i < per; i++ {
			copy(pkt[i*fl:], loop[f*fl:(f+1)*fl])
			f = (f + 1) % frames
		}
		due := start.Add(time.Duration(ts)*time.Second/time.Duration(cfg.SampleRate) - lead)
		time.Sleep(time.Until(due))
		if err := st.Send(pkt, per, ts); err != nil {
			return err
		}
		ts += uint32(per * fs)
	}
}

// toneLoop encodes n frames of a sine near toneHz that loops without a
// click. It encodes twice, so that the start of the loop follows its end.
func toneLoop(cfg sbc.Config, n int) ([]byte, error) {
	enc, err := sbc.NewFixedEncoder(cfg)
	if err != nil {
		return nil, err
	}
	ch, fs, fl := cfg.Channels(), cfg.FrameSamples(), cfg.FrameLen()
	total := n * fs
	periods := math.Round(float64(total) * toneHz / float64(cfg.SampleRate))
	pcm := make([]int16, fs*ch)
	out := make([]byte, n*fl)
	for pass := 0; pass < 2; pass++ {
		for f := 0; f < n; f++ {
			for k := 0; k < fs; k++ {
				v := int16(8000 * math.Sin(2*math.Pi*periods*float64(f*fs+k)/float64(total)))
				for c := 0; c < ch; c++ {
					pcm[k*ch+c] = v
				}
			}
			if _, err := enc.Encode(pcm, out[f*fl:]); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func must(action string, err error) {
	if err != nil {
		for {
			println("failed to " + action + ": " + err.Error())
			time.Sleep(time.Second)
		}
	}
}
