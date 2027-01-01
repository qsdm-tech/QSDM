package chain

// The QSDM-20 name rule as block-maker policy: the mempool admission layer and
// conflict keys, the block scope of ProduceBlockLead, and the proof that it
// changes no consensus rule (a block made without it is still accepted and
// applied exactly as before).

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// namesPool is a pool with the production name layers over the QSDM-20
// admission layer, judged at the next block next() and against tokens.
func namesPool(next func() (uint64, bool), tokens *QSDM20StateStore) *mempool.Mempool {
	pool := mempool.New(mempool.DefaultConfig())
	pool.SetAdmissionChecker(QSDM20NameAdmissionChecker(next, func() *QSDM20StateStore { return tokens },
		QSDM20AdmissionChecker(next, nil)))
	pool.SetConflictKeys(QSDM20NameConflictKeys(next))
	return pool
}

func namesCreate(t *testing.T, w qsdm20Wallet, nonce uint64, symbol, name string) *mempool.Tx {
	t.Helper()
	return w.signedTx(t, nonce, QSDM20MinFeeDust, qsdm20Create(symbol, name, 0, "10", "10", QSDM20MintNone, ""))
}

// Admission against the state and against the pool, on each of the pool's
// ways in (Add, AddCapped, AddCappedFrom).
func TestQSDM20NameAdmissionStateAndPool(t *testing.T) {
	setQSDM20ActivationForTest(t, 1)
	next := func() (uint64, bool) { return 2, true }
	tokens := NewQSDM20StateStore()
	gold := newQSDM20Wallet(t)
	if err := tokens.ApplyHistoricalTx(namesCreate(t, gold, 0, "GOLD", "Gold"), 1); err != nil {
		t.Fatal(err)
	}
	goldID := QSDM20TokenID(gold.address, 0)

	adders := map[string]func(*mempool.Mempool, *mempool.Tx) error{
		"Add":           func(p *mempool.Mempool, tx *mempool.Tx) error { return p.Add(tx) },
		"AddCapped":     func(p *mempool.Mempool, tx *mempool.Tx) error { return p.AddCapped(tx, 960) },
		"AddCappedFrom": func(p *mempool.Mempool, tx *mempool.Tx) error { return p.AddCappedFrom(tx, 960, "127.0.0.9", 4) },
	}
	for way, add := range adders {
		t.Run(way, func(t *testing.T) {
			pool := namesPool(next, tokens)
			for _, c := range []struct{ symbol, name, want string }{
				{"G0LD", "Other", "symbol looks the same as token " + goldID + "'s symbol GOLD"},
				{"OTHER", "GoId", "name looks the same as token " + goldID + "'s name Gold"},
				{"CE11", "Fine", QSDM20ReservedText},
				{"FINE", "cell coin", QSDM20ReservedText},
				{"FINE", "Café", QSDM20NameCharsText},
				{"FINE", "...", QSDM20NameLetterText},
			} {
				err := add(pool, namesCreate(t, newQSDM20Wallet(t), 0, c.symbol, c.name))
				var nameErr *QSDM20NameError
				if !errors.As(err, &nameErr) || err.Error() != c.want {
					t.Errorf("%s %q: %v, want %q", c.symbol, c.name, err, c.want)
				}
			}
			if pool.Size() != 0 {
				t.Fatalf("refused creates took %d pool slots", pool.Size())
			}

			// The pool: while SILVER waits, a create that looks the same is
			// refused; once it has left, the same create is admitted.
			silver := namesCreate(t, newQSDM20Wallet(t), 0, "SILVER", "Silver")
			if err := add(pool, silver); err != nil {
				t.Fatalf("SILVER: %v", err)
			}
			for _, c := range [][2]string{{"S1LVER", "Other"}, {"OTHER", "silver"}, {"SILVER", "Other"}, {"OTHER", "SiIver"}} {
				err := add(pool, namesCreate(t, newQSDM20Wallet(t), 0, c[0], c[1]))
				if !errors.Is(err, mempool.ErrConflictPending) || !strings.Contains(err.Error(), silver.ID) {
					t.Errorf("%v while SILVER waits: %v, want ErrConflictPending naming %s", c, err, silver.ID)
				}
			}
			if err := add(pool, silver); !errors.Is(err, mempool.ErrDuplicateTx) {
				t.Fatalf("the same create again: %v, want ErrDuplicateTx", err)
			}
			look := namesCreate(t, newQSDM20Wallet(t), 0, "S1LVER", "Other")
			pool.Remove(silver.ID)
			if err := add(pool, look); err != nil {
				t.Fatalf("after SILVER left the pool: %v", err)
			}
			// Other token actions and other contracts are not keyed.
			if err := add(pool, gold.signedTx(t, 1, QSDM20MinFeeDust, qsdm20Transfer(goldID, gold.address, "1"))); err != nil {
				t.Fatalf("a transfer: %v", err)
			}
			if err := add(pool, &mempool.Tx{ID: "plain", Sender: "a", Recipient: "b", Amount: 1, Fee: 0.01}); err != nil {
				t.Fatalf("a CELL transfer: %v", err)
			}
		})
	}

	// RestoreTransactions puts back what a block build drained without the
	// admission layers, and its keys come back with it.
	pool := namesPool(next, tokens)
	silver := namesCreate(t, newQSDM20Wallet(t), 0, "SILVER", "Silver")
	pool.RestoreTransactions([]*mempool.Tx{silver})
	if err := pool.Add(namesCreate(t, newQSDM20Wallet(t), 0, "OTHER", "Silver")); !errors.Is(err, mempool.ErrConflictPending) {
		t.Fatalf("after a restore: %v, want ErrConflictPending", err)
	}
}

// No rule before activation: the layer, the keys and the block scope are
// inert below the activation height and while none is set.
func TestQSDM20NameRuleInactiveBeforeActivation(t *testing.T) {
	w := newQSDM20Wallet(t)
	reserved := namesCreate(t, w, 0, "CELL", "cell coin")
	tokens := namesStore([2]string{"CELL", "cell coin"})
	layer := QSDM20NameAdmissionChecker(func() (uint64, bool) { return 4, true }, func() *QSDM20StateStore { return tokens }, nil)
	keys := QSDM20NameConflictKeys(func() (uint64, bool) { return 4, true })
	n := newI8TokenNode(nil)
	n.tokens.tokens["tok-CELL"] = &qsdm20Token{id: "tok-CELL", symbol: "CELL", name: "cell coin"}
	for _, activation := range []uint64{0, 5} {
		setQSDM20ActivationForTest(t, activation)
		if err := layer(reserved); err != nil {
			t.Errorf("activation %d, next block 4: the name layer refused: %v", activation, err)
		}
		if k := keys(reserved); k != nil {
			t.Errorf("activation %d, next block 4: keys %v", activation, k)
		}
		if s := n.bp.newQSDM20NameScopeLocked(4, true); s.active || s.check(reserved) != nil {
			t.Errorf("activation %d: the block scope at 4 is active", activation)
		}
	}
	setQSDM20ActivationForTest(t, 4)
	if err := layer(reserved); !errors.Is(err, ErrQSDM20NameRule) {
		t.Errorf("at the activation height: %v, want the name rule", err)
	}
	if s := n.bp.newQSDM20NameScopeLocked(4, true); !s.active || s.check(reserved) == nil {
		t.Error("at the activation height the block scope lets a reserved create in")
	}
	// ProduceBlock (the genesis and test path) has no name scope.
	if s := n.bp.newQSDM20NameScopeLocked(4, false); s.active {
		t.Error("ProduceBlock has an active name scope")
	}
}

// namesNodes returns a producer and a follower funded with the funder and
// wallets, with block 0 (a funder heartbeat, below the activation height 1)
// sealed on both.
func namesNodes(t *testing.T, wallets ...qsdm20Wallet) (p, f *i8TokenNode) {
	t.Helper()
	setQSDM20ActivationForTest(t, 1)
	funded := map[string]float64{MiningRewardFunderAddress: 1}
	for _, w := range wallets {
		funded[w.address] = 1
	}
	p, f = newI8TokenNode(funded), newI8TokenNode(funded)
	i8TokenSeal(t, p, f, 0)
	return p, f
}

func namesBlockIDs(blk *Block) []string {
	out := make([]string, len(blk.Transactions))
	for i, tx := range blk.Transactions {
		out[i] = tx.ID
	}
	return out
}

// Two creates that look the same, offered for one block: the first is built
// in, the other is dropped with its reason. So are a reserved name, a name
// that looks the same as a create earlier in the block, and, in the next
// block, a symbol that looks the same as one in the state. The follower
// appends both blocks with equal roots.
func TestProduceBlockLeadLeavesOutLookalikeCreates(t *testing.T) {
	ws := make([]qsdm20Wallet, 6)
	for i := range ws {
		ws[i] = newQSDM20Wallet(t)
	}
	p, f := namesNodes(t, ws...)
	first := namesCreate(t, ws[0], 0, "GOLD", "Gold")
	second := namesCreate(t, ws[1], 0, "G0LD", "Other") // the same symbol as first, by K2
	reserved := namesCreate(t, ws[2], 0, "RSV", "cell coin")
	nameLike := namesCreate(t, ws[3], 0, "SILVER", "GoId") // the same name as first, by K2
	fine := namesCreate(t, ws[4], 0, "FINE", "Fine")
	// The bare pool has no admission layers, so all five wait together, in
	// this arrival order (token transactions are tried in arrival order).
	for _, tx := range []*mempool.Tx{first, second, reserved, nameLike, fine} {
		if err := p.pool.Add(tx); err != nil {
			t.Fatal(err)
		}
	}
	blk := i8TokenSeal(t, p, f, 1)
	goldID := QSDM20TokenID(ws[0].address, 0)
	if got, want := namesBlockIDs(blk), []string{blk.Transactions[0].ID, first.ID, fine.ID}; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("block 1 holds %v, want the lead, GOLD and FINE %v", got, want)
	}
	failed := i8FailedAt(t, p.rs, blk)
	for _, c := range []struct {
		tx   *mempool.Tx
		w    qsdm20Wallet
		want string
	}{
		{second, ws[1], "symbol looks the same as token " + goldID + "'s symbol GOLD"},
		{reserved, ws[2], QSDM20ReservedText},
		{nameLike, ws[3], "name looks the same as token " + goldID + "'s name Gold"},
	} {
		r, ok := failed[c.tx.ID]
		if !ok || r.Error != c.want || r.ContractID != QSDM20ContractID {
			t.Errorf("receipt of %s: %+v, want a failed receipt %q", c.tx.ID, r, c.want)
		}
		if _, pending := p.pool.Get(c.tx.ID); pending {
			t.Errorf("%s is still pending", c.tx.ID)
		}
		if acc, _ := p.accounts.Get(c.w.address); acc == nil || acc.Nonce != 0 || acc.Balance != 1 {
			t.Errorf("a dropped create was charged: %+v", acc)
		}
	}
	if p.tokens.Count() != 2 || f.tokens.Count() != 2 {
		t.Fatalf("tokens: producer %d, follower %d, want 2", p.tokens.Count(), f.tokens.Count())
	}

	// Against the state: GOLD is a token now.
	again := namesCreate(t, ws[5], 0, "GOLD", "Gold Two")
	if err := p.pool.Add(again); err != nil {
		t.Fatal(err)
	}
	blk = i8TokenSeal(t, p, f, 2)
	if len(blk.Transactions) != 1 {
		t.Fatalf("block 2 holds %v, want only the lead", namesBlockIDs(blk))
	}
	if r := i8FailedAt(t, p.rs, blk)[again.ID]; r == nil || r.Error != "symbol looks the same as token "+goldID+"'s symbol GOLD" {
		t.Fatalf("receipt of the second GOLD: %+v", r)
	}
	if p.pool.Size() != 0 {
		t.Fatalf("%d transactions still pending", p.pool.Size())
	}
}

// The name rule is not consensus. A producer without it (qsdm20NamePolicyOff,
// as a producer that predates it, or one made elsewhere) seals creates that
// break it; a follower with the rule appends those blocks from their JSON
// with the same hashes and roots, and holds every token, exactly as before.
// The token field rules (ValidateQSDM20Action) accept every one of them.
func TestQSDM20NameRuleIsNotConsensus(t *testing.T) {
	ws := make([]qsdm20Wallet, 6)
	for i := range ws {
		ws[i] = newQSDM20Wallet(t)
	}
	p, f := namesNodes(t, ws...)
	p.bp.qsdm20NamePolicyOff = true
	txs := []*mempool.Tx{
		namesCreate(t, ws[0], 0, "GOLD", "Gold"),
		namesCreate(t, ws[1], 0, "G0LD", "GoId"),
		namesCreate(t, ws[2], 0, "CELL", "cell coin"),
		namesCreate(t, ws[3], 0, "CAFE", "Café"),
		namesCreate(t, ws[4], 0, "DOTS", "..."),
	}
	for _, tx := range txs {
		var a QSDM20Action
		if err := json.Unmarshal(tx.Payload, &a); err != nil {
			t.Fatal(err)
		}
		if err := ValidateQSDM20Action(a); err != nil {
			t.Fatalf("the field rules refuse %s %q: %v", a.Symbol, a.Name, err)
		}
		if CheckQSDM20NameRule(a.Symbol, a.Name) == nil && a.Symbol != "GOLD" && a.Symbol != "G0LD" {
			t.Fatalf("%s %q does not break the name rule", a.Symbol, a.Name)
		}
		if err := p.aware.CheckQSDM20Tx(tx); err != nil {
			t.Fatalf("CheckQSDM20Tx refuses %s: %v", tx.ID, err)
		}
		if err := p.pool.Add(tx); err != nil {
			t.Fatal(err)
		}
	}
	blk := i8TokenSeal(t, p, f, 1) // the follower appends it, or the test fails
	if len(blk.Transactions) != 1+len(txs) {
		t.Fatalf("block 1 holds %v, want the lead and all %d creates", namesBlockIDs(blk), len(txs))
	}
	for i, w := range ws[:len(txs)] {
		id := QSDM20TokenID(w.address, 0)
		if _, ok := f.tokens.Token(id); !ok {
			t.Fatalf("the follower lacks token %d (%s)", i, id)
		}
	}
	if p.tokens.StateRoot() != f.tokens.StateRoot() {
		t.Fatal("token roots differ")
	}
	// A boot replay gives the same token root.
	replay := NewQSDM20StateStore()
	for _, tx := range txs {
		if err := replay.ApplyHistoricalTx(tx, 1); err != nil {
			t.Fatalf("replay of %s: %v", tx.ID, err)
		}
	}
	if replay.StateRoot() != f.tokens.StateRoot() {
		t.Fatal("the replayed token root differs")
	}

	// The same pool on a producer with the rule: only GOLD is built in.
	q, g := namesNodes(t, ws...)
	for _, tx := range txs {
		if err := q.pool.Add(tx); err != nil {
			t.Fatal(err)
		}
	}
	blk = i8TokenSeal(t, q, g, 1)
	if len(blk.Transactions) != 2 || blk.Transactions[1].ID != txs[0].ID {
		t.Fatalf("with the rule, block 1 holds %v, want the lead and GOLD", namesBlockIDs(blk))
	}
	// And the follower with the rule takes the policy-free producer's next
	// block on top of it too: a create that looks the same as a token in its
	// state.
	late := namesCreate(t, ws[5], 0, "GOLDX", "gold")
	if err := p.pool.Add(late); err != nil {
		t.Fatal(err)
	}
	blk = i8TokenSeal(t, p, f, 2)
	if len(blk.Transactions) != 2 || blk.Transactions[1].ID != late.ID {
		t.Fatalf("block 2 holds %v, want the lead and the late create", namesBlockIDs(blk))
	}
}
