// SPDX-License-Identifier: BSD-3-Clause

package avdtp

import "testing"

func TestChooseXQ(t *testing.T) {
	c, err := ChooseXQ(AllSBC, 53)
	if err != nil || !c.XQ() || c.MaxBitpool != XQBitpool || c.Modes != ModeDual {
		t.Errorf("a speaker taking everything: %+v %v", c, err)
	}
	// No dual channel, or a low top bitpool: Choose's pick.
	noDual := AllSBC
	noDual.Modes = ModeJoint | ModeStereo
	if c, _ := ChooseXQ(noDual, 53); c.XQ() || c.Modes != ModeJoint || c.MaxBitpool != 53 {
		t.Errorf("no dual channel: %+v", c)
	}
	low := AllSBC
	low.MaxBitpool = 35
	if c, _ := ChooseXQ(low, 53); c.XQ() || c.MaxBitpool != 35 {
		t.Errorf("top bitpool 35: %+v", c)
	}
	// Between 38 and 47: XQ at the speaker's top.
	mid := AllSBC
	mid.MaxBitpool = 40
	if c, _ := ChooseXQ(mid, 53); !c.XQ() || c.MaxBitpool != 40 {
		t.Errorf("top bitpool 40: %+v", c)
	}
	if c := (AllSBC).Codec(47); c.Mode != 0 && c.FrameLen() == 0 {
		t.Error("codec")
	}
	xq, _ := ChooseXQ(AllSBC, 53)
	k := xq.Codec(int(xq.MaxBitpool))
	if rate := k.FrameLen() * 8 * 44100 / k.FrameSamples(); rate < 540_000 || rate > 560_000 {
		t.Errorf("XQ at %d bit/s", rate)
	}
}
