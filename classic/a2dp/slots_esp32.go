// SPDX-License-Identifier: BSD-3-Clause

//go:build esp32

package a2dp

// The ESP32 heap is small, so the sink keeps fewer receive buffers.
const (
	sinkQueue   = 2
	sinkRxSlots = 6
)
