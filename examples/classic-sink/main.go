//go:build tinygo

// This example is a Bluetooth speaker with A2DP. Pair a phone or a computer
// with it and play audio. It counts the SBC frames that arrive.
package main

import (
	"time"

	"tinygo.org/x/bluetooth"
	"tinygo.org/x/bluetooth/classic"
	"tinygo.org/x/bluetooth/classic/a2dp"
	"tinygo.org/x/bluetooth/classic/avdtp"
)

var adapter = bluetooth.DefaultAdapter

func main() {
	time.Sleep(2 * time.Second) // time to open the serial console

	must("enable adapter", adapter.Enable())
	host := adapter.Classic(classic.MemKeys{}) // pairings stay in memory only
	host.Name = "TinyGo speaker"
	host.Class = classic.ClassLoudspeaker
	host.Pairable = func(classic.Addr) bool { return true }
	sink := a2dp.NewSink(host)
	sink.OnStream = func(st *avdtp.Stream) {
		println("stream from", st.Link().Conn().Addr.String())
		frames, last := 0, time.Now()
		for st.Streaming() {
			m, err := st.Read(500 * time.Millisecond)
			if err != nil {
				continue // a pause, or the end of the stream
			}
			frames += m.N
			if time.Since(last) > time.Second {
				println("frames:", frames)
				last = time.Now()
			}
		}
		println("stream ended, frames:", frames)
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
