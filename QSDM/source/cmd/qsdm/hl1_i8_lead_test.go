package main

// i8 blocks in the HL1 crash and boot harness (CRITIC_GAPS item 4): blocks
// sealed by ProduceBlockLead with the block driver's funder txs as the lead,
// signed QSDM-20 txs (two open-mint races for a last unit, transfers) and
// failed attempts, whose receipts are local failed-drops (status 0, index
// past the block's txs). The hook fails at every fault point of hl1rCrash
// (H2, H3, H4, H5, H5p, H6, and H5f: H5 wrote the lines through the block's
// first failed receipt), with and without the producer transition, and the
// state directory is recovered as the runbooks do.

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
)

// hl1i8Plan is the i8 plan of the harness. fundAt is the first height the
// plan's core seals (genesis, or the first block after the historical
// prefix).
type hl1i8Plan struct {
	t                *testing.T
	fundAt           uint64
	issuerA, issuerB qsdm20ReplayWallet
	racers           [3]qsdm20ReplayWallet
	tokenA, tokenB   string
	// roots is the token root of the plan's live core after each height.
	roots map[uint64]string
}

func newHL1i8Plan(t *testing.T, fundAt uint64) *hl1i8Plan {
	t.Helper()
	p := &hl1i8Plan{t: t, fundAt: fundAt, issuerA: newQSDM20ReplayWallet(t), issuerB: newQSDM20ReplayWallet(t), roots: map[uint64]string{}}
	for i := range p.racers {
		p.racers[i] = newQSDM20ReplayWallet(t)
	}
	p.tokenA, p.tokenB = chain.QSDM20TokenID(p.issuerA.address, 0), chain.QSDM20TokenID(p.issuerB.address, 0)
	return p
}

func (p *hl1i8Plan) wallets() []qsdm20ReplayWallet {
	return []qsdm20ReplayWallet{p.issuerA, p.issuerB, p.racers[0], p.racers[1], p.racers[2]}
}

// senders is the plan of hl1rSenders: at fundAt sender a funds the block
// driver's funder and sender b every token wallet; every other block keeps
// their self-transfers.
func (p *hl1i8Plan) senders() hl1rPlan {
	return func(h uint64, sender string, nonce uint64) []*mempool.Tx {
		if h != p.fundAt {
			return nil
		}
		switch sender {
		case hl1rSenders[0]:
			return []*mempool.Tx{{ID: "hl1i8-fund-funder", Sender: sender, Recipient: chain.MiningRewardFunderAddress, Amount: 100, Nonce: nonce}}
		case hl1rSenders[1]:
			var txs []*mempool.Tx
			for i, w := range p.wallets() {
				txs = append(txs, &mempool.Tx{ID: fmt.Sprintf("hl1i8-fund-%d", i), Sender: sender, Recipient: w.address, Amount: 1, Nonce: nonce + uint64(i)})
			}
			return txs
		}
		return nil
	}
}

func (p *hl1i8Plan) nonce(c *hl1rCore, w qsdm20ReplayWallet) uint64 {
	if acc, ok := c.st.accounts.Get(w.address); ok && acc != nil {
		return acc.Nonce
	}
	return 0
}

// lead is the plan's lead. It records the core's token root after h-1. After
// fundAt the lead is a funder heartbeat (even heights) or a reward (odd
// heights), and the pooled txs are, by k = h - fundAt:
//   - 1: issuer A creates A and issuer B creates B, open mints with one unit
//     left each;
//   - 2: racers 0, 1, 2 mint A's last unit: racer 0 wins, 1 and 2 fail;
//   - 3: racers 2, 1, 0 mint B's last unit: racer 2 wins, 1 and 0 fail; and
//     issuer A sends racer 1 a unit of A;
//   - later: issuer A sends a unit of A to racer h%3;
//
// and in every block a CELL transfer from an unfunded sender, which fails.
func (p *hl1i8Plan) lead(c *hl1rCore, h uint64) (lead, pooled []*mempool.Tx) {
	if h > 0 {
		p.roots[h-1] = c.st.v2.QSDM20State.StateRoot()
	}
	if h <= p.fundAt {
		return nil, nil
	}
	funder, ok := c.st.accounts.Get(chain.MiningRewardFunderAddress)
	if !ok || funder == nil {
		p.t.Fatalf("height %d: the funder has no account", h)
	}
	n := funder.Nonce
	if h%2 == 0 {
		lead = []*mempool.Tx{{ID: fmt.Sprintf("solo-heartbeat-%d-%d", n, h), Sender: chain.MiningRewardFunderAddress,
			Recipient: chain.MiningRewardFunderAddress, Nonce: n}}
	} else {
		payload, err := legacymining.EncodePayload([]legacymining.ProofID{{0x18, byte(h)}})
		if err != nil {
			p.t.Fatal(err)
		}
		lead = []*mempool.Tx{{ID: fmt.Sprintf(legacymining.RewardIDFormat, n, "hl1i8-miner", fmt.Sprintf("%016x", h)),
			Sender: chain.MiningRewardFunderAddress, Recipient: "hl1i8-miner", Amount: 0.5, Nonce: n,
			ContractID: chain.MiningRewardContractID, Payload: payload}}
	}
	mint := func(w qsdm20ReplayWallet, token string) *mempool.Tx {
		return w.tx(p.t, p.nonce(c, w), chain.QSDM20Action{Action: chain.QSDM20ActionMint, Token: token, To: w.address, Amount: "1"})
	}
	send := func(to qsdm20ReplayWallet) *mempool.Tx {
		return p.issuerA.tx(p.t, p.nonce(c, p.issuerA), chain.QSDM20Action{Action: chain.QSDM20ActionTransfer, Token: p.tokenA, To: to.address, Amount: "1"})
	}
	switch k := h - p.fundAt; k {
	case 1:
		create := chain.QSDM20Action{Action: chain.QSDM20ActionCreate, Name: "HL1 i8 race", Decimals: chain.QSDM20Decimals(0),
			MaxSupply: "1000", InitialSupply: "999", Mint: chain.QSDM20MintOpen, MintLimit: "1"}
		a, b := create, create
		a.Symbol, b.Symbol = "HLIA", "HLIB"
		// Distinct names: the QSDM-20 name rule leaves a second create whose
		// name looks the same out of the block.
		a.Name, b.Name = "HL1 i8 race A", "HL1 i8 race B"
		pooled = append(pooled, p.issuerA.tx(p.t, 0, a), p.issuerB.tx(p.t, 0, b))
	case 2:
		for _, w := range p.racers {
			pooled = append(pooled, mint(w, p.tokenA))
		}
	case 3:
		for i := len(p.racers) - 1; i >= 0; i-- {
			pooled = append(pooled, mint(p.racers[i], p.tokenB))
		}
		pooled = append(pooled, send(p.racers[1]))
	default:
		pooled = append(pooled, send(p.racers[h%3]))
	}
	pooled = append(pooled, &mempool.Tx{ID: fmt.Sprintf("hl1i8-broke-%d", h), Sender: "hl1i8-broke", Recipient: "hl1i8-sink", Amount: 1})
	return lead, pooled
}

// hl1i8Failed returns the failed receipts the crashed core stored at h.
func hl1i8Failed(f *hl1rFixture, h uint64) map[string]bool {
	out := map[string]bool{}
	for _, r := range f.core.st.receipts.GetByBlock(h) {
		if r.Status == chain.ReceiptFailed {
			out[r.TxID] = true
		}
	}
	return out
}

// hl1i8TokenSuccesses counts the token success receipts the crashed core
// stored at heights 0 to tip.
func hl1i8TokenSuccesses(f *hl1rFixture, tip uint64) int {
	n := 0
	for h := uint64(0); h <= tip; h++ {
		for _, r := range f.core.st.receipts.GetByBlock(h) {
			if r.Status == chain.ReceiptSuccess && r.ContractID == chain.QSDM20ContractID {
				n++
			}
		}
	}
	return n
}

// hl1i8Replayed is qsdm20_actions_replayed for dir: the boot's S4 evaluation
// (hl1EvaluatePair) of the journal and the main snapshot pair, into fresh
// stores. It also returns the number of token txs in the journal's blocks.
func hl1i8Replayed(t *testing.T, dir string, policy *producerpolicy.Transition) (replayed, inJournal int) {
	t.Helper()
	blocks, err := chain.LoadChainNDJSON(filepath.Join(dir, hl1JournalName))
	if err != nil {
		t.Fatal(err)
	}
	restored, err := hl1EvaluatePair(chain.NewAccountStore(), enrollment.NewInMemoryState(), policy, blocks,
		filepath.Join(dir, hl1AccountsName), filepath.Join(dir, hl1EnrollmentName))
	if err != nil {
		t.Fatalf("evaluate the snapshot pair: %v", err)
	}
	for _, blk := range blocks {
		for _, tx := range blk.Transactions {
			if tx.ContractID == chain.QSDM20ContractID && chain.QSDM20ActiveAt(blk.Height) {
				inJournal++
			}
		}
	}
	return restored.qsdm20Actions, inJournal
}

// Every fault point with i8 blocks: the boot (after R-C4 replay for C4)
// passes S4, S4r and S5; the restored tip has the crashed core's state root
// and token root; qsdm20_actions_replayed is the plan's applied token txs up
// to the tip, as many as the crashed core's token success receipts and the
// journal's token txs; every tx of the tip has exactly one success receipt
// line, and the other lines at the tip are local failed-drops the core wrote
// (S4r keeps them: hl1S4rCheckInvariants); the next boot passes and seals the
// next i8 block.
func TestHL1i8LeadBlocksCrashAndBoot(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	setQSDM20ActivationForReplayTest(t, 1)
	for _, transition := range []bool{false, true} {
		for _, fault := range []string{"H2", "H3", "H4", "H5", "H5p", "H5f", "H6"} {
			t.Run(fmt.Sprintf("%s transition=%v", fault, transition), func(t *testing.T) {
				fundAt := uint64(0)
				if transition {
					fundAt = 3 // after hl1rTransitionPrefix's blocks 0..2
				}
				j := fundAt + 3
				p := newHL1i8Plan(t, fundAt)
				f := hl1rCrashLead(t, transition, j, fault, p.senders(), p.lead)
				p.roots[j] = f.core.st.v2.QSDM20State.StateRoot()

				// The faulted block is an i8 block: the funder's lead, token
				// txs, and failed-drop receipts past its txs.
				blkJ := f.blkJ
				if first := blkJ.Transactions[0]; first.Sender != chain.MiningRewardFunderAddress {
					t.Fatalf("block %d starts with %s, not the funder's lead", j, first.ID)
				}
				tokens := 0
				for _, tx := range blkJ.Transactions {
					if tx.ContractID == chain.QSDM20ContractID {
						tokens++
					}
				}
				failedJ := hl1i8Failed(f, j)
				if tokens != 2 || len(failedJ) != 3 {
					t.Fatalf("block %d: %d token txs and %d failed attempts, want 2 and 3", j, tokens, len(failedJ))
				}
				for _, r := range f.core.st.receipts.GetByBlock(j) {
					if r.Status == chain.ReceiptFailed && r.IndexInBlock < len(blkJ.Transactions) {
						t.Fatalf("failed receipt of %s has index %d inside the block", r.TxID, r.IndexInBlock)
					}
				}

				// Recovery as the runbooks do it: C4 never boots and is replayed
				// (R-C4); every other state boots directly.
				tip := j
				switch fault {
				case "H2":
					tip = j - 1
				case "H3":
					if _, _, err := hl1rBoot(t, f.dir, f.policy); err == nil {
						t.Fatal("the C4 crash state boots although the journal is ahead of the snapshots")
					}
					res, err, ex := hl1rReplay(t, f.dir, f.policy)
					if err != nil || ex.code != -1 || res.J == nil || res.J.Height != j || res.J.Hash != blkJ.Hash {
						t.Fatalf("replay: err=%v exit=%d", err, ex.code)
					}
				}
				st, s4r, s5, err := hl1rBootWith(t, f.dir, f.policy, hl1OSFS{}, nil)
				if err != nil {
					t.Fatalf("boot (S4, S4r, S5): %v", err)
				}
				gate := fault != "H2" && fault != "H3"
				if s4r.Gate != gate || s5.DurableTip != tip || s5.Wrote != gate {
					t.Fatalf("S4r %+v, S5 %+v (want gate %v, durable tip %d)", s4r, s5, gate, tip)
				}
				blk, ok := st.producer.LatestBlock()
				if !ok || blk.Height != tip || (tip == j && blk.Hash != blkJ.Hash) {
					t.Fatalf("restored tip %+v, want height %d", blk, tip)
				}
				if got := st.v2.StateApplier.StateRoot(); got != blk.StateRoot {
					t.Fatalf("restored state root %s, block %d has %s", got, tip, blk.StateRoot)
				}
				if got, want := st.v2.QSDM20State.StateRoot(), p.roots[tip]; want == "" || got != want {
					t.Fatalf("restored token root %s, the live core had %s at %d", got, want, tip)
				}
				// The replay count against numbers the journal does not give:
				// the plan's applied token txs (the two creates at fundAt+1,
				// racer 0's mint at +2, and at J racer 2's mint and issuer
				// A's transfer), and the crashed core's token success
				// receipts up to the tip.
				wantReplayed := 3
				if tip == j {
					wantReplayed = 5
				}
				replayed, inJournal := hl1i8Replayed(t, f.dir, f.policy)
				applied := hl1i8TokenSuccesses(f, tip)
				if replayed != wantReplayed || applied != wantReplayed || inJournal != wantReplayed {
					t.Fatalf("qsdm20_actions_replayed %d, the core applied %d token txs up to %d and the journal holds %d, want %d",
						replayed, applied, tip, inJournal, wantReplayed)
				}

				// The receipts at the tip: one success line per tx, and only
				// failed-drops of the core besides.
				failedTip := hl1i8Failed(f, tip)
				inBlock := map[string]bool{}
				for _, tx := range blk.Transactions {
					inBlock[tx.ID] = true
				}
				seen, drops := map[string]int{}, 0
				for _, r := range hl1rReceiptsAt(t, f.path(hl1ReceiptsName), tip) {
					seen[r.TxID]++
					switch {
					case inBlock[r.TxID] && r.Status == chain.ReceiptSuccess:
					case !inBlock[r.TxID] && r.Status == chain.ReceiptFailed && r.IndexInBlock >= len(blk.Transactions) && failedTip[r.TxID]:
						drops++
					default:
						t.Fatalf("receipt line at %d: %+v", tip, r)
					}
				}
				for id, k := range seen {
					if k != 1 {
						t.Fatalf("tx %s has %d receipt lines at %d", id, k, tip)
					}
				}
				for id := range inBlock {
					if seen[id] != 1 {
						t.Fatalf("tx %s of block %d has %d receipt lines", id, tip, seen[id])
					}
				}
				wantDrops := map[string]int{"H2": len(failedTip), "H5f": 1, "H6": len(failedJ)}[fault]
				if drops != wantDrops {
					t.Fatalf("%d failed-drop lines at %d, want %d", drops, tip, wantDrops)
				}

				// The next boot passes, and the next block is an i8 block.
				c := hl1rStartCore(t, f.dir, f.policy, f.signer)
				c.plan, c.lead = p.senders(), p.lead
				next := c.seal()
				if next.Height != tip+1 || next.Transactions[0].Sender != chain.MiningRewardFunderAddress {
					t.Fatalf("next block %d starts with %s", next.Height, next.Transactions[0].ID)
				}
				if w := hl1rW(t, f.dir); w.Height != next.Height || w.Source != legacymining.WatermarkSourceSeal {
					t.Fatalf("W after the next seal = %+v", w)
				}
			})
		}
	}
}
