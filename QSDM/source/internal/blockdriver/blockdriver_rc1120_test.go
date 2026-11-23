package blockdriver

import (
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// The rc1120 rules refuse nothing this driver builds. With the rc1120 rules
// height forced to 1, so the transaction rules (pkg/chain/tx_rules.go) and the
// issuance rule bind every block after genesis, and with the node's applier
// (an EnrollmentAwareApplier, which applies the rules' own gate, wired as
// v2wiring does), heartbeat and reward blocks seal with every transaction the
// driver built, the miners are paid, and each sealed block passes the follower
// checks.
func TestDriverBlocksPassTheRC1120Rules(t *testing.T) {
	chain.SetRC1120RulesHeight(1)
	t.Cleanup(func() { chain.SetRC1120RulesHeight(0) })
	h := newHarness(t, true, func(c *Config) {
		aware := chain.NewEnrollmentAwareApplier(c.Accounts, chain.NewEnrollmentApplier(c.Accounts, enrollment.NewInMemoryState()))
		bp := chain.NewBlockProducer(c.Pool, aware, chain.DefaultProducerConfig())
		aware.SetHeightFn(func() uint64 { return bp.TipHeight() + 1 })
		c.Producer = bp
		c.FlatRewardPerBlock = 1.0 // below the scheduled reward, so the issuance rule passes it
	})

	h.d.tick() // genesis: a heartbeat
	rewardTicks := 0
	for i := 0; i < 6; i++ {
		if i%2 == 0 {
			h.ledger.add(t, "qsdm1alice", 3)
			h.ledger.add(t, "qsdm1bob", 1)
			rewardTicks++
		}
		h.d.tick()
		h.noFreeze(t)
		h.noFailStop(t)
	}

	blocks := h.bp.AllBlocks()
	if len(blocks) != 7 || h.d.Stats().BlocksSealed != 7 {
		t.Fatalf("%d blocks (%d sealed), want 7", len(blocks), h.d.Stats().BlocksSealed)
	}
	for _, b := range blocks[1:] {
		if err := chain.CheckBlockTxRules(b); err != nil {
			t.Fatalf("height %d: %v", b.Height, err)
		}
		if err := chain.CheckBlockIssuance(b); err != nil {
			t.Fatalf("height %d: %v", b.Height, err)
		}
		if b.Height%2 == 1 {
			if len(b.Transactions) != 2 || b.Transactions[0].ContractID != chain.MiningRewardContractID {
				t.Fatalf("reward block %d holds %d txs: %+v", b.Height, len(b.Transactions), b.Transactions)
			}
		} else {
			assertHeartbeatOnly(t, b)
		}
	}
	if got, want := balanceOf(h, "qsdm1alice"), float64(rewardTicks)*0.75; got != want {
		t.Fatalf("alice %v, want %v", got, want)
	}
	if got, want := balanceOf(h, "qsdm1bob"), float64(rewardTicks)*0.25; got != want {
		t.Fatalf("bob %v, want %v", got, want)
	}
}
