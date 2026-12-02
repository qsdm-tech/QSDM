package chain

// The PoE rules over a REAL chain copy (env HL2_REALCHAIN_DIR: a copy of a
// state directory with qsdm_chain.ndjson). It reads blocks only (no
// snapshot, no key) and prints counts, heights and IDs of committed
// transactions, never payloads.
//
//  1. At height 0 (unset) verifyBlockPoE accepts every block.
//  2. With the rules active from genesis (height 1), the committed-history
//     index is folded block by block exactly as a validator does; every block
//     without a wallet transfer passes, and the only refused blocks are those
//     holding a historical (parent-less) wallet transfer. That is why the
//     activation height must lie above the chain tip.
//  3. Liveness: at every height, the parent source (the two newest committed
//     IDs, PoEParentCandidates' rule) gives parents that pass the rules for a
//     new transfer in the next block.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/poe"
)

func TestPoERealChainShape(t *testing.T) {
	dir := os.Getenv("HL2_REALCHAIN_DIR")
	if dir == "" {
		t.Skip("HL2_REALCHAIN_DIR (a copy of a state directory) is not set")
	}
	blocks, err := LoadChainNDJSON(filepath.Join(dir, "qsdm_chain.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) == 0 {
		t.Fatal("empty chain")
	}

	// 1. Unset: nothing is checked, every block passes.
	withPoEActivation(t, 0)
	bp := &BlockProducer{}
	for _, b := range blocks {
		if err := bp.verifyBlockPoE(b); err != nil {
			t.Fatalf("height 0: block %d refused: %v", b.Height, err)
		}
	}

	// 2 and 3. Active from height 1, the index folded block by block.
	withPoEActivation(t, 1)
	hist := &poeHistory{}
	hist.rebuild(nil)
	refused := map[uint64]string{}
	reasons := map[string]int{}
	walletAt := map[uint64]int{}
	liveFail := 0
	var prevIDs []string // newest first, valid parent IDs of the committed window
	for _, b := range blocks {
		for _, tx := range b.Transactions {
			if tx != nil && tx.ContractID == WalletTransferContractID {
				walletAt[b.Height]++
			}
		}
		if b.Height >= 1 {
			if err := verifyWithHistory(hist, b); err != nil {
				refused[b.Height] = err.Error()
				reasons[poe.Reason(err)]++
			}
			// Liveness: a fresh transfer naming the two newest committed IDs.
			if len(prevIDs) >= 2 {
				id := fmt.Sprintf("poe-live-probe-%012d", b.Height)
				if err := checkWalletTransferParents(id, prevIDs[:2], poeLookup{committed: hist.committed}); err != nil {
					liveFail++
					if liveFail < 5 {
						t.Errorf("liveness at %d: %v", b.Height, err)
					}
				}
			}
		}
		hist.fold(b)
		if !hist.inStep(true, b.Height) {
			t.Fatalf("index out of step after block %d", b.Height)
		}
		var ids []string
		for j := len(b.Transactions) - 1; j >= 0; j-- {
			if tx := b.Transactions[j]; tx != nil && poe.ValidParentID(tx.ID) {
				ids = append(ids, tx.ID)
			}
		}
		if len(ids) > 0 {
			prevIDs = append(ids, prevIDs...)
			if len(prevIDs) > 4 {
				prevIDs = prevIDs[:4]
			}
		}
	}
	for h := range refused {
		if walletAt[h] == 0 {
			t.Errorf("block %d has no wallet transfer but is refused: %s", h, refused[h])
		}
	}
	for h := range walletAt {
		if h >= 1 && refused[h] == "" {
			t.Logf("note: block %d holds a wallet transfer that passes the rules", h)
		}
	}
	var hs []uint64
	for h := range walletAt {
		hs = append(hs, h)
	}
	sort.Slice(hs, func(i, j int) bool { return hs[i] < hs[j] })
	tip := blocks[len(blocks)-1]
	out, _ := json.Marshal(map[string]any{
		"blocks": len(blocks), "tip_height": tip.Height, "tip_hash": tip.Hash,
		"wallet_transfer_blocks": hs, "refused_blocks_if_active_from_1": len(refused), "refused_reasons": reasons,
		"liveness_failures": liveFail, "index_ids_at_tip": hist.size(), "newest_parents_at_tip": prevIDs,
	})
	t.Logf("HL2_POE_REALCHAIN %s", out)
	if liveFail != 0 {
		t.Fatalf("%d heights without usable parents", liveFail)
	}
}

// verifyWithHistory is verifyBlockPoE against an explicit index.
func verifyWithHistory(h *poeHistory, blk *Block) error {
	if !PoEActiveAt(blk.Height) {
		return nil
	}
	s := &poeBlockScope{active: true, height: blk.Height, hist: h}
	if !h.readyForHeight(blk.Height) {
		return errors.New("index not ready")
	}
	s.earlier = make(map[string]struct{}, len(blk.Transactions))
	s.remaining = make(map[string]int, len(blk.Transactions))
	for _, tx := range blk.Transactions {
		if tx != nil && tx.ID != "" {
			s.remaining[tx.ID]++
		}
	}
	for i, tx := range blk.Transactions {
		if tx == nil {
			continue
		}
		if err := s.check(tx); err != nil {
			return fmt.Errorf("block %d tx %d (%s): %w", blk.Height, i, tx.ID, err)
		}
		s.include(tx)
	}
	return nil
}
