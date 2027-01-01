package legacymining

import (
	"math"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// Network rewards rule 4: from the activation height the owner epoch cap
// counts the miner's 85 % share, in the Ledger (OnDurableBlock) and in the
// S12 derivation from the chain; the totals keep the whole reward.
func lmNetworkRewards(t *testing.T, height uint64) {
	t.Helper()
	if err := chain.SetNetworkRewards(chain.NetworkRewardsConfig{ActivationHeight: height,
		OpsFund: strings.Repeat("a1", 32), PlayFund: strings.Repeat("b2", 32),
		SecurityFund: strings.Repeat("c3", 32)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{}) })
}

func TestLedgerNetworkRewardsOwnerCapCountsMinerShare(t *testing.T) {
	lmNetworkRewards(t, 1)
	h, _ := newLedgerHarnessV2(t, true)
	h.g.set(func(g *ledgerFakeGuard) { g.cfg.OwnerEpochCapCell = 2 })
	h.cell = 2
	h.accept(ltMinerA)
	if _, err := h.tick(); err != nil {
		t.Fatal(err)
	}
	h.noFreeze()
	_, got := h.l.OwnerEpochEmitted(ltMinerA)
	if math.Abs(got-1.7) > 1e-9 {
		t.Fatalf("owner epoch amount %v, want the miner's share 1.7 of 2", got)
	}
	if err := h.l.CheckOwnerEpoch(ltMinerA); err != nil {
		t.Fatalf("1.7 counted against a cap of 2: %v", err)
	}
}

func TestReconcileNetworkRewardsOwnerEmitted(t *testing.T) {
	requireHLSQLite(t)
	lmNetworkRewards(t, 1)
	w := newRCWorld(t, 9)
	b1 := w.bootV2(rcV2Hash, nil)
	b1.mustClean()
	b1.acceptThree()
	blk := b1.tick()
	b2 := w.bootV2(rcV2Hash, nil)
	b2.mustClean()
	r := b2.rep
	var gross float64
	for _, tx := range blk.Transactions {
		gross += tx.Amount
		want := chain.OwnerCapCountedCell(blk.Height, tx.Amount)
		if d := want - 0.85*tx.Amount; d < -1e-9 || d > 3e-8+1e-9 { // the miner keeps up to 3 dust of flooring
			t.Fatalf("counted %v of %v", want, tx.Amount)
		}
		if got := r.OwnerEmitted[tx.Recipient]; math.Abs(got-want) > 1e-12 {
			t.Fatalf("S12 owner emitted %v, want %v", got, want)
		}
		if _, c := b2.ledger.OwnerEpochEmitted(tx.Recipient); math.Abs(c-want) > 1e-12 {
			t.Fatalf("ledger epoch emitted %v, want %v", c, want)
		}
	}
	if math.Abs(r.Totals.Emitted-gross) > 1e-9 {
		t.Fatalf("totals %v, want the whole rewards %v", r.Totals.Emitted, gross)
	}
}

// DefaultRewardCell (the reward the PreSeal and I3 bounds use where the
// driver's own value is not at hand) follows the 4.56 CELL rule from the
// activation height.
func TestDefaultRewardCellNetworkRewards(t *testing.T) {
	lmNetworkRewards(t, 1_190_000)
	if got := DefaultRewardCell(1_189_999); got != 3.56490987 {
		t.Fatalf("below the height: %v", got)
	}
	if got := DefaultRewardCell(1_190_000); got != 4.56 {
		t.Fatalf("from the height: %v", got)
	}
}
