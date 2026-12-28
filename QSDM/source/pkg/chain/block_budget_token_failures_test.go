package chain

// The i8 differential with real QSDM-20 failures (CRITIC_GAPS item 5): signed
// token txs, each admitted against the committed state (CheckQSDM20Tx, as the
// token route admits them), fail in the block for token reasons: open mints
// racing for the last unit of two tokens, and mints admitted before their
// token's renounce. The producer is ProduceBlockLead on the production
// applier (EnrollmentAwareApplier with the token store, its height the next
// block's, as v2wiring.AttachToProducer sets it); an unchanged follower
// appends every block decoded from its JSON.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// i8TokenNode is one node of the token differential.
type i8TokenNode struct {
	bp       *BlockProducer
	pool     *mempool.Mempool
	accounts *AccountStore
	aware    *EnrollmentAwareApplier
	tokens   *QSDM20StateStore
	rs       *ReceiptStore
}

func newI8TokenNode(funded map[string]float64) *i8TokenNode {
	n := &i8TokenNode{pool: mempool.New(mempool.DefaultConfig()), accounts: NewAccountStore(),
		tokens: NewQSDM20StateStore(), rs: NewReceiptStore()}
	for addr, cell := range funded {
		n.accounts.Credit(addr, cell)
	}
	n.aware = NewEnrollmentAwareApplier(n.accounts, nil)
	n.aware.SetTaskStateStore(NewTaskStateStore())
	n.aware.SetStreamStateStore(NewStreamStateStore())
	n.aware.SetRecoveryCapsuleStateStore(NewRecoveryCapsuleStateStore())
	n.aware.SetQSDM20StateStore(n.tokens)
	n.bp = NewBlockProducer(n.pool, n.aware, DefaultProducerConfig())
	n.bp.SetAppendReceiptStore(n.rs)
	n.aware.SetHeightFn(func() uint64 { return n.bp.TipHeight() + 1 })
	return n
}

// i8TokenSeal seals block h on p with ProduceBlockLead (a funder heartbeat as
// the lead) and appends it, decoded from its JSON, on the follower f. Hash,
// block root, applier root and token root must be equal on both nodes.
func i8TokenSeal(t *testing.T, p, f *i8TokenNode, h uint64) *Block {
	t.Helper()
	lead := i8Heartbeat(h)
	blk, err := p.bp.ProduceBlockLead([]*mempool.Tx{lead})
	if err != nil {
		t.Fatalf("ProduceBlockLead at %d: %v", h, err)
	}
	if blk.Height != h || blk.Transactions[0].ID != lead.ID {
		t.Fatalf("block %d starts with %s, want block %d led by %s", blk.Height, blk.Transactions[0].ID, h, lead.ID)
	}
	tokens := 0
	for _, tx := range blk.Transactions {
		if tx.ContractID == QSDM20ContractID {
			tokens++
		}
	}
	if tokens > QSDM20MaxTxsPerBlock || i8PooledBytes(blk, 1) > BlockPoolTxBudgetBytes {
		t.Fatalf("block %d: %d token txs, %d pooled bytes", h, tokens, i8PooledBytes(blk, 1))
	}
	raw, err := json.Marshal(blk)
	if err != nil {
		t.Fatal(err)
	}
	var wire Block
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if err := f.bp.TryAppendExternalBlock(&wire); err != nil {
		t.Fatalf("the unchanged follower refused block %d: %v", h, err)
	}
	got, ok := f.bp.LatestBlock()
	if !ok || got.Height != h || got.Hash != blk.Hash || got.StateRoot != blk.StateRoot {
		t.Fatalf("follower tip %+v, producer block %d %s %s", got, h, blk.Hash, blk.StateRoot)
	}
	if a, b := p.aware.StateRoot(), f.aware.StateRoot(); a != b || a != blk.StateRoot {
		t.Fatalf("block %d: applier roots %s (producer) and %s (follower), block root %s", h, a, b, blk.StateRoot)
	}
	if a, b := p.tokens.StateRoot(), f.tokens.StateRoot(); a != b {
		t.Fatalf("block %d: token roots %s (producer) and %s (follower)", h, a, b)
	}
	return blk
}

// i8FailedAt returns the failed receipts of height h by tx ID, and checks that
// each is a local failed-drop: status 0 and an index past the block's txs.
func i8FailedAt(t *testing.T, rs *ReceiptStore, blk *Block) map[string]*TxReceipt {
	t.Helper()
	out := map[string]*TxReceipt{}
	for _, r := range rs.GetByBlock(blk.Height) {
		if r.Status != ReceiptFailed {
			continue
		}
		if r.IndexInBlock < len(blk.Transactions) {
			t.Fatalf("failed receipt of %s at %d has index %d inside the block (%d txs)", r.TxID, blk.Height, r.IndexInBlock, len(blk.Transactions))
		}
		out[r.TxID] = r
	}
	return out
}

// Real token failures in ProduceBlockLead blocks:
//   - block 2 tries 28 token txs, every one admitted against the committed
//     state: 16 apply (the cap binds, not the bytes) and 12 fail, 7 open
//     mints that lost the race for RACEA's last unit and 5 RENO mints after
//     RENO's renounce. The failures cost an attempt but no bytes (the 28
//     tried txs take more than BlockPoolTxBudgetBytes) and do not count
//     toward QSDM20MaxTxsPerBlock; a failed sender pays nothing and keeps
//     its nonce;
//   - block 3 holds only the lead: the 10 RACEB mints left pending by the
//     cap all lost RACEB's last unit to a mint in block 2. ProduceBlock
//     (the pre-i8 drain) refuses that same pool with "all transactions
//     failed state application"; ProduceBlockLead seals it.
//
// The follower's hash, block root, applier root and token root equal the
// producer's after every block, and a boot replay of the token txs
// (ApplyHistoricalTx) gives the same token root.
func TestProduceBlockLeadRealTokenFailuresOnFollower(t *testing.T) {
	setQSDM20ActivationForTest(t, 1)
	withPoEActivation(t, 1)
	withTxIDUnique(t, 1)
	wallets := func(n int) []qsdm20Wallet {
		out := make([]qsdm20Wallet, n)
		for i := range out {
			out[i] = newQSDM20Wallet(t)
		}
		return out
	}
	issA, issR, issB := newQSDM20Wallet(t), newQSDM20Wallet(t), newQSDM20Wallet(t)
	xs, bs, ys := wallets(8), wallets(18), wallets(11)
	funded := map[string]float64{MiningRewardFunderAddress: 1}
	for _, w := range append(append(append([]qsdm20Wallet{issA, issR, issB}, xs...), bs...), ys...) {
		funded[w.address] = 1
	}
	p, f := newI8TokenNode(funded), newI8TokenNode(funded)
	admit := func(txs ...*mempool.Tx) {
		t.Helper()
		for _, tx := range txs {
			if err := p.aware.CheckQSDM20Tx(tx); err != nil {
				t.Fatalf("admission of %s against the committed state: %v", tx.ID, err)
			}
			if err := p.pool.Add(tx); err != nil {
				t.Fatalf("pool.Add(%s): %v", tx.ID, err)
			}
		}
	}
	tx := func(w qsdm20Wallet, nonce uint64, a QSDM20Action) *mempool.Tx {
		return w.signedTx(t, nonce, QSDM20MinFeeDust, a)
	}
	mint := func(w qsdm20Wallet, token, amount string) *mempool.Tx {
		return tx(w, 0, qsdm20MintAction(token, w.address, amount))
	}

	i8TokenSeal(t, p, f, 0)
	raceA, reno, raceB := QSDM20TokenID(issA.address, 0), QSDM20TokenID(issR.address, 0), QSDM20TokenID(issB.address, 0)
	admit(tx(issA, 0, qsdm20Create("RACEA", "Race A", 0, "1000", "999", QSDM20MintOpen, "1")),
		tx(issR, 0, qsdm20Create("RENO", "Renounced", 0, "1000000", "0", QSDM20MintOpen, "5")),
		tx(issB, 0, qsdm20Create("RACEB", "Race B", 0, "1000", "999", QSDM20MintOpen, "1")))
	if b1 := i8TokenSeal(t, p, f, 1); len(b1.Transactions) != 4 || p.tokens.Count() != 3 {
		t.Fatalf("block 1 has %d txs and the store %d tokens, want the 3 creates", len(b1.Transactions), p.tokens.Count())
	}

	// Block 2's pool, in arrival order, every tx admitted against the
	// committed state after block 1.
	var xMints, bEarly, bLate, yMints []*mempool.Tx
	for _, w := range xs {
		xMints = append(xMints, mint(w, raceA, "1"))
	}
	for _, w := range bs[:13] {
		bEarly = append(bEarly, mint(w, reno, "5"))
	}
	renounce := tx(issR, 1, qsdm20Renounce(reno))
	for _, w := range bs[13:] {
		bLate = append(bLate, mint(w, reno, "5"))
	}
	for _, w := range ys {
		yMints = append(yMints, mint(w, raceB, "1"))
	}
	admit(xMints...)
	admit(bEarly...)
	admit(renounce)
	admit(bLate...)
	admit(yMints...)

	b2 := i8TokenSeal(t, p, f, 2)
	want := []string{b2.Transactions[0].ID, xMints[0].ID}
	want = append(want, i8IDs(bEarly)...)
	want = append(want, renounce.ID, yMints[0].ID)
	if got := i8IDs(b2.Transactions); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("block 2 txs:\n  got  %v\n  want %v", got, want)
	}
	if n := len(b2.Transactions) - 1; n != QSDM20MaxTxsPerBlock {
		t.Fatalf("block 2 applied %d token txs, want the cap %d", n, QSDM20MaxTxsPerBlock)
	}
	failed2 := i8FailedAt(t, p.rs, b2)
	if len(failed2) != 12 {
		t.Fatalf("block 2 has %d failed receipts, want 12", len(failed2))
	}
	tried := 0
	for i, m := range append(append([]*mempool.Tx(nil), xMints[1:]...), bLate...) {
		r := failed2[m.ID]
		wantErr := ErrQSDM20OverMaxSupply.Error()
		if i >= len(xMints)-1 {
			wantErr = ErrQSDM20MintingOff.Error()
		}
		if r == nil || r.ContractID != QSDM20ContractID || !strings.Contains(r.Error, wantErr) {
			t.Fatalf("receipt of %s = %+v, want a failure with %q", m.ID, r, wantErr)
		}
		tried += i8Span(m)
	}
	for _, m := range b2.Transactions[1:] {
		tried += i8Span(m)
	}
	if used := i8PooledBytes(b2, 1); tried <= BlockPoolTxBudgetBytes || used+i8Span(yMints[1]) > BlockPoolTxBudgetBytes {
		t.Fatalf("the tried txs take %d bytes and the block %d (next tx %d): the test lost its point (budget %d)",
			tried, used, i8Span(yMints[1]), BlockPoolTxBudgetBytes)
	}
	for _, m := range yMints[1:] {
		if _, ok := p.pool.Get(m.ID); !ok {
			t.Fatalf("%s left the pool although the cap kept it out", m.ID)
		}
		if _, ok := p.rs.Get(m.ID); ok {
			t.Fatalf("%s has a receipt although it was not tried", m.ID)
		}
	}

	// Block 3: every pending tx fails. The pre-i8 drain refuses the block;
	// it restores the pool, and the lead seals it.
	if _, err := p.bp.ProduceBlock(); err == nil || !strings.Contains(err.Error(), "all transactions failed state application") {
		t.Fatalf("ProduceBlock on the losers' pool: %v, want all transactions failed", err)
	}
	if got := p.pool.Size(); got != len(yMints)-1 {
		t.Fatalf("pool %d after the refused drain, want %d", got, len(yMints)-1)
	}
	b3 := i8TokenSeal(t, p, f, 3)
	if len(b3.Transactions) != 1 || p.pool.Size() != 0 {
		t.Fatalf("block 3 has %d txs and the pool %d, want the lead alone and an empty pool", len(b3.Transactions), p.pool.Size())
	}
	failed3 := i8FailedAt(t, p.rs, b3)
	for _, m := range yMints[1:] {
		if r := failed3[m.ID]; r == nil || !strings.Contains(r.Error, ErrQSDM20OverMaxSupply.Error()) {
			t.Fatalf("receipt of %s at 3 = %+v", m.ID, r)
		}
	}
	if len(failed3) != len(yMints)-1 {
		t.Fatalf("block 3 has %d failed receipts, want %d", len(failed3), len(yMints)-1)
	}

	// Failures cost nothing; the token state is the same on both nodes.
	losers := append(append(append([]qsdm20Wallet(nil), xs[1:]...), bs[13:]...), ys[1:]...)
	for _, n := range []*i8TokenNode{p, f} {
		for _, w := range losers {
			acc, ok := n.accounts.Get(w.address)
			if !ok || acc.Nonce != 0 || acc.Balance != 1 {
				t.Fatalf("failed sender %s: %+v", w.address[:8], acc)
			}
			if bal := n.tokens.BalancesOf(w.address); len(bal) != 0 {
				t.Fatalf("failed sender %s holds %+v", w.address[:8], bal)
			}
		}
		for id, want := range map[string]QSDM20Token{
			raceA: {Mint: QSDM20MintOpen, MaxSupply: "1000", Minted: "1000", Holders: 2},
			raceB: {Mint: QSDM20MintOpen, MaxSupply: "1000", Minted: "1000", Holders: 2},
			reno:  {Mint: QSDM20MintNone, MaxSupply: "65", Minted: "65", Holders: 13},
		} {
			tok, ok := n.tokens.Token(id)
			if !ok || tok.Mint != want.Mint || tok.MaxSupply != want.MaxSupply || tok.Minted != want.Minted || tok.Holders != want.Holders {
				t.Fatalf("token %s: %+v", id[:8], tok)
			}
		}
	}

	// A boot replays the token txs of the journal (ApplyHistoricalTx) to the
	// same token root.
	replayed, actions := NewQSDM20StateStore(), 0
	for _, blk := range p.bp.AllBlocks() {
		for _, btx := range blk.Transactions {
			if btx.ContractID != QSDM20ContractID {
				continue
			}
			if err := replayed.ApplyHistoricalTx(btx, blk.Height); err != nil {
				t.Fatalf("replay of %s at %d: %v", btx.ID, blk.Height, err)
			}
			actions++
		}
	}
	if actions != 3+QSDM20MaxTxsPerBlock || replayed.StateRoot() != p.tokens.StateRoot() {
		t.Fatalf("replayed %d token txs to root %s, live root %s", actions, replayed.StateRoot(), p.tokens.StateRoot())
	}

	// Admission now sees the spent supply and the renounce.
	if err := p.aware.CheckQSDM20Tx(mint(ys[1], raceB, "1")); err == nil || !strings.Contains(err.Error(), ErrQSDM20OverMaxSupply.Error()) {
		t.Fatalf("a RACEB mint after the race: %v", err)
	}
	if err := p.aware.CheckQSDM20Tx(mint(bs[13], reno, "5")); err == nil || !strings.Contains(err.Error(), ErrQSDM20MintingOff.Error()) {
		t.Fatalf("a RENO mint after the renounce: %v", err)
	}
	t.Logf("block 2: %d token txs applied, %d failed, %d bytes tried, %d in the block; block 3: the lead and %d failures",
		len(b2.Transactions)-1, len(failed2), tried, i8PooledBytes(b2, 1), len(failed3))
}
