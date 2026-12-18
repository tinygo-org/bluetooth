//go:build tinygo && (rp2040 || rp2350)

// This example is a Bluetooth speaker with A2DP that plays on an I2S
// amplifier such as the MAX98357A. Connect DIN to GP2, BCLK to GP3 and
// LRC to GP4. Pair a phone or a computer with it and play audio.
package main

import (
	"machine"
	"time"

	pio "github.com/tinygo-org/pio/rp2-pio"
	"github.com/tinygo-org/pio/rp2-pio/piolib"
	"tinygo.org/x/bluetooth"
	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/avdtp"
	"tinygo.org/x/bluetooth/classic/sbc"
)

var adapter = bluetooth.DefaultAdapter

// One SBC frame is at most 16 blocks of 8 subbands on 2 channels.
var (
	pcm [16 * 8 * 2]int16
	out [16 * 8]uint32
)

func main() {
	time.Sleep(2 * time.Second) // time to open the serial console

	// The CYW43439 driver uses PIO0.
	sm, err := pio.PIO1.ClaimStateMachine()
	must("claim a state machine", err)
	i2s, err := piolib.NewI2S(sm, machine.GPIO2, machine.GPIO3)
	must("start I2S", err)
	rate := 48000
	i2s.SetSampleFrequency(uint32(rate))

	must("enable adapter", adapter.Enable())
	host := adapter.Classic(classic.MemKeys{}) // pairings stay in memory only
	host.Name = "TinyGo speaker"
	host.Class = classic.ClassLoudspeaker
	host.Pairable = func(classic.Addr) bool { return true }
	sink := a2dp.NewSink(host)
	sink.OnStream = func(st *avdtp.Stream) {
		println("stream from", st.Link().Conn().Addr.String())
		dec := sbc.NewDecoder()
		for st.Streaming() {
			m, err := st.Read(500 * time.Millisecond)
			if err != nil {
				continue // a pause, or the end of the stream
			}
			f := m.Frames
			for n := 0; n < m.N && len(f) > 0; n++ {
				c, size, err := dec.Decode(f, pcm[:])
				if err != nil {
					println("decode:", err.Error())
					break
				}
				f = f[size:]
				if c.SampleRate != rate {
					rate = c.SampleRate
					i2s.SetSampleFrequency(uint32(rate))
				}
				samples := c.FrameSamples()
				for i := 0; i < samples; i++ {
					// Half volume, so a 3.3V supply does not sag.
					l, r := pcm[i]>>1, pcm[i]>>1
					if c.Channels() == 2 {
						l, r = pcm[2*i]>>1, pcm[2*i+1]>>1
					}
					out[i] = uint32(uint16(l)) | uint32(uint16(r))<<16
				}
				i2s.WriteStereo(out[:samples])
			}
		}
		println("stream ended")
	}
	must("start classic", host.Init())
	must("set scan", host.SetScan(true, true))
	println("bluetooth classic up:", host.Addr().String())

	select {}
}

func must(action string, err error) {
	if err != nil {
		for {
			println("failed to " + action + ": " + err.Error())
			time.Sleep(time.Second)
		}
	}
}
