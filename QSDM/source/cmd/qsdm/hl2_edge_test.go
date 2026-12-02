package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// On a copy of a real state directory (HL2_REALCHAIN_DIR), a restore with a
// configured relay-only height above the tip is identical to height 0: the
// rule changes nothing below H.
func TestHL2EdgeRealChainRestoreShadow(t *testing.T) {
	dir := os.Getenv("HL2_REALCHAIN_DIR")
	if dir == "" {
		t.Skip("HL2_REALCHAIN_DIR (a copy of a state directory) is not set")
	}
	prev := chain.EdgeRelayOnlyActivationHeight()
	t.Cleanup(func() { chain.SetEdgeRelayOnlyActivationHeight(prev) })
	_, _, zero := hl2RestoreRealChain(t, dir, "edge-height-0")
	settings := hl2RealChainSettings()
	settings.EdgeRelayOnlyActivationHeight = 999_999_999
	_, _, shadow := hl2RestoreRealChainWith(t, dir, "edge-shadow-999999999", settings)
	z, s := zero, shadow
	z.Label, s.Label = "", ""
	if z != s {
		t.Fatalf("restore differs with a configured relay-only height:\n  0:      %+v\n  shadow: %+v", zero, shadow)
	}
}

// HL2 edge x the HL2 append/replay paths (S4r, the HL1 tail replay and
// production through the HL1 hook), as for PoE: with the relay-only height
// the producer drops a local resource proof at and above H with a failed
// receipt, and the enforced blocks pass S4r and the tail replay; at 0 local
// proofs seal as before; raising H below such a block makes S4r refuse
// instead of diverging.

func hl2edgeWithActivation(t *testing.T, h uint64) {
	t.Helper()
	prev := chain.EdgeRelayOnlyActivationHeight()
	chain.SetEdgeRelayOnlyActivationHeight(h)
	t.Cleanup(func() { chain.SetEdgeRelayOnlyActivationHeight(prev) })
}

func hl2edgeTaskTx(t *testing.T, id, sender, action, payload string, amount float64, nonce uint64) *mempool.Tx {
	t.Helper()
	body, err := json.Marshal(chain.TaskAction{ID: id, Sender: sender, TaskID: "qsdm-edge-worker", Action: action,
		Amount: amount, Payload: payload, Nonce: nonce, Timestamp: "2026-10-12T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	return &mempool.Tx{ID: id, Sender: sender, Amount: amount, Nonce: nonce, ContractID: chain.TaskContractID, Payload: body}
}

// hl2edgePlan: sender 0 stakes and funds qsdm-edge-worker at height 1, then
// submits one local CPU proof per block (round h).
func hl2edgePlan(t *testing.T) hl1rPlan {
	return func(h uint64, sender string, nonce uint64) []*mempool.Tx {
		if sender != hl1rSenders[0] {
			return nil
		}
		if h == 0 {
			return nil
		}
		if h == 1 {
			return []*mempool.Tx{
				hl2edgeTaskTx(t, "hl2edge-stake", sender, "stake", "", 1, nonce),
				hl2edgeTaskTx(t, "hl2edge-fund", sender, "fund", "", 2, nonce+1),
			}
		}
		digest := fmt.Sprintf("%064x", h)
		payload := fmt.Sprintf(`{"round":%d,"slot":%d,"source":"qsdm-edge-worker-cpu","resource":"cpu","submission_value":%q,"reward_amount":0.05,"proof":{"algorithm":"sha256-iterated","units":50000,"digest":%q}}`, h, h*60, digest, digest)
		return []*mempool.Tx{hl2edgeTaskTx(t, fmt.Sprintf("hl2edge-local-%04d", h), sender, "submit", payload, 0, nonce)}
	}
}

func TestHL2EdgeProducerDropsLocalProofAtH(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const from = 4
	hl2edgeWithActivation(t, from)
	c := hl1rStartCore(t, t.TempDir(), nil, hl1rSigner(t))
	c.plan = hl2edgePlan(t)
	for h := uint64(0); h <= from+1; h++ {
		blk := c.seal()
		id := fmt.Sprintf("hl2edge-local-%04d", blk.Height)
		switch {
		case blk.Height < 2:
		case blk.Height < from:
			if !hl2poeHasTx(blk, id) {
				t.Fatalf("block %d dropped the local proof below H", blk.Height)
			}
		default:
			if hl2poeHasTx(blk, id) {
				t.Fatalf("block %d includes a local proof at/above H", blk.Height)
			}
			r, ok := c.st.receipts.Get(id)
			if !ok || r.Status != chain.ReceiptFailed || !strings.Contains(r.Error, chain.ErrEdgeRelayOnly.Error()) {
				t.Fatalf("receipt of the local proof at %d = %+v (ok=%v)", blk.Height, r, ok)
			}
		}
	}
	st, ok := c.st.v2.TaskState.GetTask("qsdm-edge-worker")
	if !ok || st.PendingRewardAmount < 0.0999 || st.PendingRewardAmount > 0.1001 {
		t.Fatalf("task state: pending %v (want 2 rounds below H)", st.PendingRewardAmount)
	}
}

func TestHL2EdgeEnforcedBlocksPassS4rAndTailReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const from, n = 3, 5
	hl2edgeWithActivation(t, from)
	f := hl1rCrashPlan(t, false, n, "H5", hl2edgePlan(t))
	_, s4r, s5, err := hl1rBootWith(t, f.dir, nil, hl1OSFS{}, nil)
	if err != nil {
		t.Fatalf("boot (S4r) with the relay-only rule active: %v", err)
	}
	if !s4r.Gate || s4r.Height != n || !s5.Wrote || s5.DurableTip != n {
		t.Fatalf("S4r = %+v, S5 = %+v", s4r, s5)
	}
	g := hl1rCrashPlan(t, false, n, "H3", hl2edgePlan(t))
	res, err, ex := hl1rReplay(t, g.dir, nil)
	if err != nil || ex.code != -1 || res.J.Height != n || res.J.Hash != g.blkJ.Hash {
		t.Fatalf("tail replay with the rule active: err=%v exit=%d", err, ex.code)
	}
}

func TestHL2EdgeInertAtZeroAndRefusedWhenRaisedBelowHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const n = 5
	hl2edgeWithActivation(t, 0)
	f := hl1rCrashPlan(t, false, n, "H5", hl2edgePlan(t))
	if !hl2poeHasTx(f.blkJ, fmt.Sprintf("hl2edge-local-%04d", n)) {
		t.Fatal("at height 0 the local proof was not sealed")
	}
	chain.SetEdgeRelayOnlyActivationHeight(3)
	if _, _, _, err := hl1rBootWith(t, f.dir, nil, hl1OSFS{}, nil); err == nil || !strings.Contains(err.Error(), chain.ErrEdgeRelayOnly.Error()) {
		t.Fatalf("boot with H raised below a local-proof block: err=%v, want a relay-only refusal", err)
	}
	if w := hl1rW(t, f.dir); w.Height != n-1 {
		t.Fatalf("W moved to %d after the refusal", w.Height)
	}
	chain.SetEdgeRelayOnlyActivationHeight(0)
	if _, s4r, s5, err := hl1rBootWith(t, f.dir, nil, hl1OSFS{}, nil); err != nil || !s4r.Gate || !s5.Wrote || s5.DurableTip != n {
		t.Fatalf("boot at height 0: err=%v S4r=%+v S5=%+v", err, s4r, s5)
	}
}
