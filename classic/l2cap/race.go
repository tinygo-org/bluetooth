//go:build race

package l2cap

// The race detector can't see that slot reuse is safe by count, so slots aren't reused under it.
const reuseSlots = false
