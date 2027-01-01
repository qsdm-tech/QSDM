package main

import (
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// H8 (a) on the producer's own seal: a QSDM-20 token tx at or above the
// activation height neither counts in hl1_unexpected_tx_family_total nor
// latches the canary FREEZE (it did on 945d8c0: TRIPPED.json cause
// tx-family at the first token block). Below the height it still does.
func TestHL1HookQSDM20TokenFamily(t *testing.T) {
	prev := chain.QSDM20ActivationHeight()
	t.Cleanup(func() { chain.SetQSDM20ActivationHeight(prev) })
	token := &mempool.Tx{ID: "qsdm20-1", Sender: strings.Repeat("e", 64), Nonce: 0, Fee: 0.000001,
		ContractID: chain.QSDM20ContractID, Payload: []byte(`{"action":"create"}`)}
	stream := &mempool.Tx{ID: "stream-1", Sender: "a", Recipient: "b", ContractID: chain.StreamContractID}
	for _, tc := range []struct {
		name       string
		activation uint64
		height     uint64
		canary     bool
		txs        []*mempool.Tx
		count      uint64
		freeze     bool
	}{
		{"token tx at the activation height, canary (mode public)", 1_400_000, 1_400_000, true, []*mempool.Tx{hl1Heartbeat(1), token}, 0, false},
		{"token tx above the activation height, canary", 1_400_000, 1_400_123, true, []*mempool.Tx{hl1Heartbeat(1), token}, 0, false},
		{"token tx one block below, canary", 1_400_000, 1_399_999, true, []*mempool.Tx{hl1Heartbeat(1), token}, 1, true},
		{"token tx with QSDM-20 off, canary", 0, 1_400_000, true, []*mempool.Tx{hl1Heartbeat(1), token}, 1, true},
		{"token tx beside a stream, canary", 1_400_000, 1_400_000, true, []*mempool.Tx{hl1Heartbeat(1), token, stream}, 1, true},
		{"token tx below the height, Stage A (no canary)", 1_400_000, 1_399_999, false, []*mempool.Tx{hl1Heartbeat(1), token}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chain.SetQSDM20ActivationHeight(tc.activation)
			rec := &hl1Recorder{}
			h, guard := hl1TestHook(rec, &hl1FailStopRecord{}, &hl1DurableTip{}, tc.canary)
			h.LocalSeal.Store(true)
			h.OnSealedBlock(hl1TestBlock(tc.height, tc.txs...))
			if got := h.Metrics.unexpected.Load(); got != tc.count {
				t.Fatalf("hl1_unexpected_tx_family_total = %d, want %d", got, tc.count)
			}
			fz := guard.Freezes()
			if tc.freeze != (len(fz) == 1) || (tc.freeze && !strings.HasPrefix(fz[0], legacymining.CauseTxFamily+":")) {
				t.Fatalf("freezes = %q, want freeze=%v", fz, tc.freeze)
			}
		})
	}
}
