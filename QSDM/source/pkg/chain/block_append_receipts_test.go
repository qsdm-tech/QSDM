package chain

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// legacyStoreExternalAppendReceipts is the previous release's storeExternalAppendReceipts (a trial copy of the whole state per
// tx), the reference for the receipts test below.
func legacyStoreExternalAppendReceipts(rs *ReceiptStore, blk *Block, preBlock ChainReplayApplier, now time.Time) {
	if rs == nil || blk == nil || preBlock == nil {
		return
	}
	sequential := preBlock.ChainReplayClone()
	for i, tx := range blk.Transactions {
		if tx == nil {
			continue
		}
		receipt := &TxReceipt{
			TxID:         tx.ID,
			BlockHeight:  blk.Height,
			BlockHash:    blk.Hash,
			Fee:          tx.Fee,
			GasUsed:      tx.GasLimit,
			Timestamp:    now,
			IndexInBlock: i,
		}
		trial := sequential.ChainReplayClone()
		if err := trial.ApplyTx(tx); err != nil {
			receipt.Status = ReceiptFailed
			receipt.Error = err.Error()
			failData := map[string]interface{}{"error": err.Error()}
			applyReceiptContractFromTx(receipt, tx, failData)
			receipt.Logs = []LogEntry{{Topic: "TxFailed", Data: failData, Index: 0}}
			rs.Store(receipt)
			continue
		}
		if err := sequential.ApplyTx(tx); err != nil {
			receipt.Status = ReceiptFailed
			receipt.Error = err.Error()
			seqFail := map[string]interface{}{
				"error": fmt.Sprintf("sequential apply after successful trial: %v", err),
			}
			applyReceiptContractFromTx(receipt, tx, seqFail)
			receipt.Logs = []LogEntry{{Topic: "TxFailed", Data: seqFail, Index: 0}}
			rs.Store(receipt)
			return
		}
		receipt.Status = ReceiptSuccess
		okData := map[string]interface{}{
			"sender": tx.Sender, "recipient": tx.Recipient, "amount": tx.Amount,
		}
		applyReceiptContractFromTx(receipt, tx, okData)
		receipt.Logs = []LogEntry{{Topic: "TxApplied", Data: okData, Index: 0}}
		rs.Store(receipt)
	}
}

// Receipts from the one-pass replay equal the old trial-copy receipts, for a block whose txs all apply and for one
// with failing txs in it (which TryAppendExternalBlock never passes on, but the function must still get right).
func TestExternalAppendReceiptsMatchTrialCopies(t *testing.T) {
	f := newPulseFix(t, activeParams())
	pool := string(f.pool.ID())
	stranger, _ := pulse.NewKeyPair()
	f.accounts.Credit(string(f.m1.ID()), 3)
	var txs []*mempool.Tx
	join1 := f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool})
	join1.ID = "join1"
	f.nonces[string(f.m1.ID())]++
	join2 := f.pulseTx(f.m2, PulseAction{Op: "join", Pool: pool})
	join2.ID = "join2"
	f.nonces[string(f.m2.ID())]++
	bad := f.pulseTx(f.m1, PulseAction{Op: "join", Pool: string(stranger.ID())}) // fails: unknown pool
	bad.ID = "bad-pool"
	leaveNon := f.pulseTx(stranger, PulseAction{Op: "leave"}) // fails: not a member
	leaveNon.ID = "leave-nonmember"
	transfer := &mempool.Tx{ID: "transfer", Sender: string(f.m1.ID()), Recipient: string(f.m2.ID()), Amount: 0.5,
		Fee: 0.001, Nonce: f.nonces[string(f.m1.ID())]}
	f.nonces[string(f.m1.ID())]++
	leave := f.pulseTx(f.m2, PulseAction{Op: "leave"})
	leave.ID = "leave"
	txs = append(txs, join1, join2, bad, leaveNon, transfer, leave)

	for name, block := range map[string][]*mempool.Tx{
		"all apply":     {join1, join2, transfer, leave},
		"some fail too": txs,
	} {
		blk := &Block{Height: f.height, Hash: "h-" + name, Transactions: block}
		now := time.Unix(1_800_000_000, 0).UTC()
		pre := f.aware.ChainReplayClone()
		oldRS, newRS := NewReceiptStore(), NewReceiptStore()
		legacyStoreExternalAppendReceipts(oldRS, blk, pre, now)
		storeExternalAppendReceipts(newRS, blk, pre, now)
		for _, tx := range block {
			o, okO := oldRS.Get(tx.ID)
			n, okN := newRS.Get(tx.ID)
			if okO != okN {
				t.Fatalf("%s %s: stored %v vs %v", name, tx.ID, okO, okN)
			}
			oj, _ := json.Marshal(o)
			nj, _ := json.Marshal(n)
			if string(oj) != string(nj) {
				t.Fatalf("%s %s: receipts differ\nold %s\nnew %s", name, tx.ID, oj, nj)
			}
		}
		if f.aware.StateRoot() != pre.StateRoot() {
			t.Fatalf("%s: receipts changed the live state", name)
		}
	}
}
