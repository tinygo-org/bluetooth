//go:build !race

package l2cap

// reuseSlots: the receive slots are reused (see race.go).
const reuseSlots = true
