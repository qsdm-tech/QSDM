package legacymining

import (
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// setQSDM20Height sets the package-level QSDM-20 activation height for one test.
func setQSDM20Height(t *testing.T, h uint64) {
	t.Helper()
	prev := chain.QSDM20ActivationHeight()
	chain.SetQSDM20ActivationHeight(h)
	t.Cleanup(func() { chain.SetQSDM20ActivationHeight(prev) })
}

func ltTokenTx(id, sender string, nonce uint64) *mempool.Tx {
	return &mempool.Tx{ID: id, Sender: sender, Nonce: nonce, ContractID: chain.QSDM20ContractID,
		Fee: float64(chain.QSDM20MinFeeDust) / float64(chain.DustPerCell), Payload: []byte(`{"action":"burn"}`)}
}

// I7: a QSDM-20 token tx is clean in a block at or above the activation
// height and a violation below it, with no height, or under another contract.
func TestAuditTxFamiliesQSDM20ActivationHeight(t *testing.T) {
	sender := strings.Repeat("e", 64)
	for _, tc := range []struct {
		name       string
		activation uint64
		height     uint64
		contract   string
		violations int
	}{
		{"at the activation height", 100, 100, chain.QSDM20ContractID, 0},
		{"above the activation height", 100, 5000, chain.QSDM20ContractID, 0},
		{"one block below", 100, 99, chain.QSDM20ContractID, 1},
		{"no activation height (off)", 0, 100, chain.QSDM20ContractID, 1},
		{"another token contract", 100, 100, "qsdm/token/v2", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setQSDM20Height(t, tc.activation)
			tx := ltTokenTx("qsdm20-x", sender, 0)
			tx.ContractID = tc.contract
			blk := &chain.Block{Height: tc.height, Transactions: []*mempool.Tx{tx}}
			for _, policy := range []TxFamilyPolicy{{}, {Enrollment: true}} {
				v := AuditTxFamiliesWith(blk, policy)
				if len(v) != tc.violations {
					t.Fatalf("policy %+v: %d violations %+v, want %d", policy, len(v), v, tc.violations)
				}
				if tc.violations == 1 && (v[0].TxID != "qsdm20-x" || v[0].ContractID != tc.contract) {
					t.Fatalf("violation %+v", v[0])
				}
			}
		})
	}
}

// A token tx does not open a door for other families: a stream tx beside it
// in an active block is still the one violation.
func TestAuditTxFamiliesQSDM20DoesNotAdmitOthers(t *testing.T) {
	setQSDM20Height(t, 1)
	blk := &chain.Block{Height: 10, Transactions: []*mempool.Tx{
		ltTokenTx("tok", strings.Repeat("e", 64), 0),
		{ID: "s", Sender: ltMinerC, Recipient: ltMinerB, ContractID: chain.StreamContractID},
	}}
	if v := AuditTxFamilies(blk); len(v) != 1 || v[0].TxID != "s" {
		t.Fatalf("violations %+v, want only the stream tx", v)
	}
}

// H8 (b): a local block carrying mining rewards and a token tx that paid the
// 100-dust fee (debited from its sender, credited to no one) passes I1-I7 at
// the activation height: no FREEZE, the rewards are marked paid, and the
// funder checks (I4, I5) do not see the fee. Below the height, or with no
// height, the same block FREEZEs with CauseTxFamily only.
func TestLedgerQSDM20TokenTxWithFeeBurn(t *testing.T) {
	for _, tc := range []struct {
		name       string
		activation uint64
		freeze     bool
	}{
		{"active", 1, false},
		{"below the activation height", 1_000_000, true},
		{"switched off", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setQSDM20Height(t, tc.activation)
			h := newLedgerHarness(t, ltMinerA, ltMinerB)
			h.accept(ltMinerA)
			h.accept(ltMinerB)
			claims, txs, err := h.prepare()
			if err != nil {
				t.Fatalf("PreSeal: %v", err)
			}
			sender := strings.Repeat("e", 64)
			h.accts.Credit(sender, 1)
			token := ltTokenTx("qsdm20-fee", sender, 0)
			// The token applier's CELL effect (ApplyEconomicTxAtHeight):
			// ChargeAndBumpNonce(sender, fee, nonce), no credit anywhere.
			h.beforeH8 = func() {
				if err := h.accts.ChargeAndBumpNonce(sender, token.Fee, token.Nonce); err != nil {
					panic(err)
				}
			}
			fBefore := *h.funder()
			blk, err := h.seal(true, append(txs, token)...)
			if len(blk.Transactions) != len(txs)+1 {
				t.Fatalf("fixture: %d txs in the block", len(blk.Transactions))
			}
			if acc, _ := h.accts.Get(sender); acc.Nonce != 1 || acc.Balance != 1-token.Fee {
				t.Fatalf("sender after the fee: %+v", acc)
			}
			if tc.freeze {
				if err == nil || !strings.Contains(err.Error(), CauseTxFamily) || strings.Contains(err.Error(), "invariant:I") {
					t.Fatalf("OnDurableBlock = %v, want only %s", err, CauseTxFamily)
				}
				h.firstFreeze(CauseTxFamily)
				return
			}
			if err != nil {
				t.Fatalf("OnDurableBlock: %v", err)
			}
			h.noFreeze()
			if h.l.Outstanding() != 0 {
				t.Fatalf("outstanding %d after the block", h.l.Outstanding())
			}
			for _, c := range claims {
				for _, id := range c.IDs {
					if _, ok := h.l.paid[id]; !ok {
						t.Fatalf("proof %x not marked paid", id)
					}
				}
			}
			// The funder paid exactly the rewards; the fee touched it not at all.
			want := fBefore.Balance
			for _, tx := range txs {
				want -= tx.Amount + tx.Fee
			}
			if f := h.funder(); f.Nonce != fBefore.Nonce+uint64(len(txs)) || f.Balance != want {
				t.Fatalf("funder %+v, before %+v, want balance %v", f, fBefore, want)
			}
		})
	}
}
