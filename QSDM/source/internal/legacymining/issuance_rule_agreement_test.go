package legacymining

import (
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// The follower issuance rule (chain.CheckBlockIssuance) and the producer's
// own I3 bound (PreSeal, checkRewardsLocked, hl-audit) must be the same number
// at every height, or an honest block could be refused (rule tighter) or the
// rule would admit what the producer never pays (rule looser).
func TestIssuanceRuleMatchesTheLedgerBound(t *testing.T) {
	if chain.IssuanceSumSlack != RewardSumSlack {
		t.Fatalf("slack %v, ledger %v", chain.IssuanceSumSlack, RewardSumSlack)
	}
	check := func(label string) {
		for _, h := range []uint64{1, 7, 300_000, 1_166_611, 1_209_999, 1_210_000, 1_210_001, 10_132_469, 10_132_470, 12_623_040, 12_623_041} {
			if a, b := chain.ScheduledRewardCell(h), DefaultRewardCell(h); a != b {
				t.Fatalf("%s h=%d: rule %v, ledger %v", label, h, a, b)
			}
		}
	}
	_ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{})
	check("network rewards off")
	if err := chain.SetNetworkRewards(chain.NetworkRewardsConfig{ActivationHeight: 1_210_000,
		OpsFund: strings.Repeat("a1", 32), PlayFund: strings.Repeat("b2", 32), SecurityFund: strings.Repeat("c3", 32)}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{}) }()
	check("network rewards from 1,210,000")
}
