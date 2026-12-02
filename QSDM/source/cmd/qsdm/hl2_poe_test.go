package main

// HL2 x Proof-of-Entanglement: the PoE parent rules on the HL2 boot and
// recovery paths that append or replay blocks outside the normal seal:
//
//   - S4r (hl1RepairTipReceipts): RestoreChain(prefix) on a scratch producer,
//     then TryAppendExternalBlock(N), which runs verifyBlockPoE;
//   - the HL1 tail replay (hl1RunReplay): the replay stack's RestoreChain,
//     then TryAppendExternalBlock(J);
//   - production through the HL1 persistence hook (ProduceBlock).
//
// With an activation height they must accept the producer's enforced blocks
// and refuse a block the producer could not have made; at height 0 (the
// default) they must replay parent-less transfers exactly as before.

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/poe"
	"github.com/blackbeardONE/QSDM/pkg/wallet"
)

func hl2poeWithActivation(t *testing.T, h uint64) {
	t.Helper()
	prev := chain.PoEActivationHeight()
	chain.SetPoEActivationHeight(h)
	t.Cleanup(func() { chain.SetPoEActivationHeight(prev) })
}

// hl2poeTransfer is a signed qsdm/wallet-transfer/v1 tx of 1 CELL from ws
// with envelope nonce envNonce (the account nonce + 1).
func hl2poeTransfer(t *testing.T, ws *wallet.WalletService, id string, envNonce uint64, parents []string) *mempool.Tx {
	t.Helper()
	env := wallet.TransactionData{
		ID:          id,
		Sender:      ws.GetAddress(),
		Recipient:   "abababababababababababababababababababababababababababababababab",
		Amount:      1,
		Fee:         0.01,
		ParentCells: parents,
		Nonce:       envNonce,
		PublicKey:   hex.EncodeToString(ws.GetPublicKey()),
		Timestamp:   time.Unix(1_790_000_000, 0).UTC().Format(time.RFC3339),
	}
	canonical, err := env.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := ws.SignData(canonical)
	if err != nil {
		t.Fatal(err)
	}
	env.Signature = hex.EncodeToString(sig)
	payload, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	return &mempool.Tx{
		ID: env.ID, Sender: env.Sender, Recipient: env.Recipient,
		Amount: env.Amount, Fee: env.Fee, Nonce: env.Nonce - 1,
		ContractID: chain.WalletTransferContractID, Payload: payload,
		Signature: env.Signature, PublicKey: env.PublicKey,
	}
}

// hl2poePlan funds ws from sender a at height 1, then from height `from` on
// adds one wallet transfer per block next to a's self-transfer. With
// withParents the transfer names the self-transfers of sender b at h-1 and
// h-2 (b sends one per block from genesis, so its nonce at height h is h).
func hl2poePlan(t *testing.T, ws *wallet.WalletService, from uint64, withParents bool) hl1rPlan {
	return func(h uint64, sender string, nonce uint64) []*mempool.Tx {
		if sender != hl1rSenders[0] {
			return nil
		}
		if h == 1 {
			return []*mempool.Tx{{ID: "hl2poe-fund-wallet-0001", Sender: sender, Recipient: ws.GetAddress(), Amount: 100, Nonce: nonce}}
		}
		if h < from {
			return nil
		}
		parents := []string{}
		if withParents {
			parents = []string{fmt.Sprintf("hl1r-%s-%d", hl1rSenders[1], h-1), fmt.Sprintf("hl1r-%s-%d", hl1rSenders[1], h-2)}
		}
		self := &mempool.Tx{ID: fmt.Sprintf("hl1r-%s-%d", sender, nonce), Sender: sender, Recipient: sender, Nonce: nonce}
		return []*mempool.Tx{self, hl2poeTransfer(t, ws, fmt.Sprintf("hl2poe-transfer-%04d", h), h-from+1, parents)}
	}
}

func hl2poeHasTx(b *chain.Block, id string) bool {
	for _, tx := range b.Transactions {
		if tx != nil && tx.ID == id {
			return true
		}
	}
	return false
}

func hl2poeWallet(t *testing.T) *wallet.WalletService {
	t.Helper()
	ws, err := wallet.NewWalletService()
	if err != nil {
		t.Fatalf("NewWalletService: %v", err)
	}
	return ws
}

// Enforced blocks (PoE active from 3, every transfer with committed parents)
// pass S4r's scratch replay and the HL1 tail replay.
func TestHL2PoEEnforcedBlocksPassS4rAndTailReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const from, n = 3, 5
	hl2poeWithActivation(t, from)
	ws := hl2poeWallet(t)

	t.Run("S4r", func(t *testing.T) {
		f := hl1rCrashPlan(t, false, n, "H5", hl2poePlan(t, ws, from, true))
		for h := uint64(from); h <= n; h++ {
			b, ok := f.core.st.producer.GetBlock(h)
			if !ok || !hl2poeHasTx(b, fmt.Sprintf("hl2poe-transfer-%04d", h)) {
				t.Fatalf("block %d does not include its transfer (the producer refused valid parents)", h)
			}
		}
		_, s4r, s5, err := hl1rBootWith(t, f.dir, nil, hl1OSFS{}, nil)
		if err != nil {
			t.Fatalf("boot (S4r) with PoE active: %v", err)
		}
		if !s4r.Gate || s4r.Height != n || s4r.Written != len(f.blkJ.Transactions) {
			t.Fatalf("S4r = %+v", s4r)
		}
		if !s5.Wrote || s5.DurableTip != n {
			t.Fatalf("S5 = %+v", s5)
		}
	})

	t.Run("tail replay", func(t *testing.T) {
		f := hl1rCrashPlan(t, false, n, "H3", hl2poePlan(t, ws, from, true))
		res, err, ex := hl1rReplay(t, f.dir, nil)
		if err != nil || ex.code != -1 {
			t.Fatalf("replay with PoE active: err=%v exit=%d", err, ex.code)
		}
		if res.J.Height != n || res.J.Hash != f.blkJ.Hash {
			t.Fatalf("replayed %d %s, want %d %s", res.J.Height, res.J.Hash, n, f.blkJ.Hash)
		}
		if w := hl1rW(t, f.dir); w.Height != n || w.Hash != f.blkJ.Hash {
			t.Fatalf("W after replay = %+v", w)
		}
	})
}

// The producer (through the HL1 hook) drops a parent-less transfer with a
// failed receipt naming the PoE rule; the block still seals.
func TestHL2PoEProducerDropsParentlessTransfer(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const from = 3
	hl2poeWithActivation(t, from)
	ws := hl2poeWallet(t)
	c := hl1rStartCore(t, t.TempDir(), nil, hl1rSigner(t))
	c.plan = hl2poePlan(t, ws, from, false)
	for h := uint64(0); h < from; h++ {
		c.seal()
	}
	blk := c.seal()
	id := fmt.Sprintf("hl2poe-transfer-%04d", blk.Height)
	if hl2poeHasTx(blk, id) {
		t.Fatalf("block %d includes the parent-less transfer", blk.Height)
	}
	r, ok := c.st.receipts.Get(id)
	if !ok || r.Status != chain.ReceiptFailed || !strings.Contains(r.Error, poe.ErrParentCount.Error()) {
		t.Fatalf("receipt of the parent-less transfer = %+v (ok=%v)", r, ok)
	}
}

// At height 0 nothing changes: parent-less transfers seal, S4r and the tail
// replay accept them. Booting the same state with an activation height at or
// below such a block makes S4r refuse (exit 78, W unchanged) instead of
// diverging: the rollback caveat of the runsheet.
func TestHL2PoEInertAtZeroAndRefusedWhenRaisedBelowHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const from, n = 3, 5
	hl2poeWithActivation(t, 0)
	ws := hl2poeWallet(t)

	f := hl1rCrashPlan(t, false, n, "H5", hl2poePlan(t, ws, from, false))
	if !hl2poeHasTx(f.blkJ, fmt.Sprintf("hl2poe-transfer-%04d", n)) {
		t.Fatal("at height 0 the parent-less transfer was not sealed")
	}

	chain.SetPoEActivationHeight(from)
	_, _, _, err := hl1rBootWith(t, f.dir, nil, hl1OSFS{}, nil)
	if err == nil || !errors.Is(err, poe.ErrParentCount) && !strings.Contains(err.Error(), poe.ErrParentCount.Error()) {
		t.Fatalf("boot with PoE raised below a parent-less block: err=%v, want a PoE refusal", err)
	}
	if w := hl1rW(t, f.dir); w.Height != n-1 {
		t.Fatalf("W moved to %d after the refusal", w.Height)
	}

	chain.SetPoEActivationHeight(0)
	_, s4r, s5, err := hl1rBootWith(t, f.dir, nil, hl1OSFS{}, nil)
	if err != nil {
		t.Fatalf("boot at height 0: %v", err)
	}
	if !s4r.Gate || s4r.Written != len(f.blkJ.Transactions) || !s5.Wrote || s5.DurableTip != n {
		t.Fatalf("S4r = %+v, S5 = %+v", s4r, s5)
	}

	g := hl1rCrashPlan(t, false, n, "H3", hl2poePlan(t, ws, from, false))
	if _, err, ex := hl1rReplay(t, g.dir, nil); err != nil || ex.code != -1 {
		t.Fatalf("tail replay at height 0: err=%v exit=%d", err, ex.code)
	}
}
