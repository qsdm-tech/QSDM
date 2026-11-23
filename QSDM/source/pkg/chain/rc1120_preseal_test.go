package chain

// ProduceBlock has two sealing paths: the plain one, and the pre-seal BFT one
// (SetPreSealBFTRound: a speculative apply on a copy of the state, the round,
// then the live apply). The rc1120 scopes run in both, so the producer drops
// what the rc1120 rules refuse on either path and never seals a block its
// followers refuse.

import (
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

func TestRC1120Scopes_PreSealBFTPathDropsRefusedTx(t *testing.T) {
	t.Run("transaction rules", func(t *testing.T) {
		setRC1120ForTest(t, 1)
		signer := newTaskSigner(t)
		p := newTxRulesNode(t)
		p.accounts.Credit(signer.sender, 10)
		rs := NewReceiptStore()
		p.bp.SetAppendReceiptStore(rs)
		rounds := 0
		p.bp.SetPreSealBFTRound(func(*Block) error { rounds++; return nil })
		p.produce(t, funderHeartbeat(0))

		feeTask := signer.tx(t, stakeAction("stake-with-fee"))
		feeTask.Fee = 4
		beat := trWith(funderHeartbeat(1), func(tx *mempool.Tx) { tx.ID = "heartbeat-1" })
		blk := p.produce(t, &mempool.Tx{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1}, feeTask, beat)
		if rounds != 2 {
			t.Fatalf("the pre-seal round ran %d times, want 2", rounds)
		}
		if len(blk.Transactions) != 1 || blk.Transactions[0].ID != "heartbeat-1" {
			t.Fatalf("block 1 holds %d txs", len(blk.Transactions))
		}
		if balanceOf(p.accounts, "alice") != 100 || balanceOf(p.accounts, signer.sender) != 10 {
			t.Fatalf("a dropped tx was applied: alice %v, task sender %v", balanceOf(p.accounts, "alice"), balanceOf(p.accounts, signer.sender))
		}
		for id, rule := range map[string]string{"alice-pays": RC1120RuleFamily, "stake-with-fee": RC1120RuleShape} {
			r, ok := rs.Get(id)
			if !ok || r.Status != ReceiptFailed || !strings.Contains(r.Error, ErrTxRule.Error()) || !strings.Contains(r.Error, rule) {
				t.Fatalf("receipt of %s: %+v (want TxFailed by %s)", id, r, rule)
			}
		}
		if err := CheckBlockTxRules(blk); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("issuance rule", func(t *testing.T) {
		setIssuanceRuleForTest(t, 1)
		p := newIssuanceNode(t)
		env, transfer := signedWalletTransfer(t)
		p.accounts.Credit(env.Sender, 10)
		p.bp.SetPreSealBFTRound(func(*Block) error { return nil })
		p.produce(t, funderHeartbeat(0))
		blk := p.produce(t, funderReward(1, "overpaid", 90_000_001), transfer)
		if len(blk.Transactions) != 1 || blk.Transactions[0].ID != transfer.ID {
			t.Fatalf("block 1 holds %d txs", len(blk.Transactions))
		}
		if balanceOf(p.accounts, "overpaid") != 0 {
			t.Fatal("the producer paid the over-schedule reward")
		}
		if err := CheckBlockIssuance(blk); err != nil {
			t.Fatal(err)
		}
	})
}
