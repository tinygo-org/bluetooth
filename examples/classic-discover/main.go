//go:build tinygo || linux

// This example finds Bluetooth Classic (BR/EDR) devices that are
// discoverable, and prints them.
package main

import (
	"time"

	"tinygo.org/x/bluetooth"
	"tinygo.org/x/bluetooth/classic"
)

var adapter = bluetooth.DefaultAdapter

func main() {
	time.Sleep(2 * time.Second) // time to open the serial console

	must("enable adapter", adapter.Enable())
	host := adapter.Classic(classic.MemKeys{})
	must("start classic", host.Init())
	println("bluetooth classic up:", host.Addr().String())

	for {
		println("searching...")
		devices, err := host.Inquiry(10 * time.Second)
		if err != nil {
			println("inquiry failed:", err.Error())
		}
		for _, d := range devices {
			println(d.Addr.String(), d.RSSI, d.Name)
		}
	}
}

func must(action string, err error) {
	if err != nil {
		for {
			println("failed to " + action + ": " + err.Error())
			time.Sleep(time.Second)
		}
	}
}
