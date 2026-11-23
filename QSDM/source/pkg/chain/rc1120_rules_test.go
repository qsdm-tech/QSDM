package chain

import "testing"

// The rc1120 rules share one height: zero is never, and from a non-zero height
// every rc1120 rule (the issuance rule first) binds at that height and above.
func TestRC1120RulesHeight_OneHeightForEveryRule(t *testing.T) {
	t.Cleanup(func() { SetRC1120RulesHeight(0) })

	SetRC1120RulesHeight(0)
	for _, h := range []uint64{0, 1, 1_210_000, 1 << 62} {
		if RC1120RulesActiveAt(h) || IssuanceRuleActiveAt(h) {
			t.Fatalf("height 0 must mean never; active at %d", h)
		}
	}
	if blk := blockOf(5, funderReward(0, "overpaid", 90_000_001)); CheckBlockIssuance(blk) != nil {
		t.Fatal("the issuance rule refused a block while the rc1120 height is 0")
	}

	SetRC1120RulesHeight(100)
	if RC1120RulesHeight() != 100 {
		t.Fatalf("height %d, want 100", RC1120RulesHeight())
	}
	for h, want := range map[uint64]bool{0: false, 99: false, 100: true, 101: true} {
		if RC1120RulesActiveAt(h) != want || IssuanceRuleActiveAt(h) != want {
			t.Fatalf("height %d: rc1120 %v, issuance %v, want %v", h, RC1120RulesActiveAt(h), IssuanceRuleActiveAt(h), want)
		}
	}
	if blk := blockOf(99, funderReward(0, "overpaid", 90_000_001)); CheckBlockIssuance(blk) != nil {
		t.Fatal("the issuance rule refused a block below the rc1120 height")
	}
	if blk := blockOf(100, funderReward(0, "overpaid", 90_000_001)); CheckBlockIssuance(blk) == nil {
		t.Fatal("the issuance rule accepted an over-schedule block at the rc1120 height")
	}
}
