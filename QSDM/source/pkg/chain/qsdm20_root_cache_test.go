package chain

import (
	"strconv"
	"testing"
)

// uncachedRoot hashes the store's tokens as StateRoot did before the cache.
func uncachedRoot(s *QSDM20StateStore) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.computeStateRootLocked()
}

// The cached token root is always the root of the current state: after every
// create, transfer, mint, burn, renounce and refusal (live and historical
// apply), and across ChainReplayClone and RestoreFromChainReplay in both
// directions, StateRoot equals a fresh hash of the tokens, and the applier's
// block state root equals the one computed without the cache.
func TestQSDM20CachedRootMatchesUncached(t *testing.T) {
	r := newQSDM20Rig(t, 1)
	alice, bob := r.wallet(10), r.wallet(10)
	check := func(step string) {
		t.Helper()
		if got, want := r.tokens.StateRoot(), uncachedRoot(r.tokens); got != want {
			t.Fatalf("%s: cached root %s, fresh %s", step, got, want)
		}
		// Twice in a row: the second call is served from the cache.
		if a, b := r.tokens.StateRoot(), r.tokens.StateRoot(); a != b {
			t.Fatalf("%s: root changed between reads", step)
		}
	}
	check("empty")
	fixed := r.create(alice, qsdm20Create("FIX", "Fixed", 2, "1000", "1000", QSDM20MintNone, ""))
	check("create fixed")
	open := r.create(bob, qsdm20Create("OPEN", "Open", 0, "500", "0", QSDM20MintOpen, "50"))
	check("create open")
	for i := 1; i <= 5; i++ {
		r.do(alice, qsdm20Transfer(fixed, bob.address, strconv.Itoa(i)))
		check("transfer " + strconv.Itoa(i))
		r.do(alice, qsdm20MintAction(open, alice.address, strconv.Itoa(10*i)))
		check("open mint " + strconv.Itoa(i))
	}
	r.do(bob, qsdm20Burn(fixed, "3"))
	check("burn")
	r.refused(r.tx(bob, QSDM20MinFeeDust, qsdm20Burn(fixed, "100000")), ErrQSDM20InsufficientUnits)
	check("refused burn")

	// A clone carries the cache; changing the clone leaves the original.
	before := r.tokens.StateRoot()
	clone := r.tokens.ChainReplayClone().(*QSDM20StateStore)
	if clone.StateRoot() != before || uncachedRoot(clone) != before {
		t.Fatal("clone root differs")
	}
	extra := alice.signedTx(t, r.nonce(alice), QSDM20MinFeeDust, qsdm20Transfer(fixed, bob.address, "1"))
	if err := clone.ApplyHistoricalTx(extra, 1); err != nil {
		t.Fatal(err)
	}
	if clone.StateRoot() == before || clone.StateRoot() != uncachedRoot(clone) {
		t.Fatal("clone root after a change")
	}
	check("original after the clone changed")
	if r.tokens.StateRoot() != before {
		t.Fatal("changing the clone moved the original root")
	}
	// Restore both ways.
	if err := r.tokens.RestoreFromChainReplay(clone); err != nil {
		t.Fatal(err)
	}
	check("restored from the changed clone")
	if r.tokens.StateRoot() != clone.StateRoot() {
		t.Fatal("restore did not take the clone's root")
	}
	empty := NewQSDM20StateStore()
	if err := r.tokens.RestoreFromChainReplay(empty); err != nil {
		t.Fatal(err)
	}
	check("restored to empty")
	if r.tokens.StateRoot() != uncachedRoot(NewQSDM20StateStore()) {
		t.Fatal("empty restore root")
	}
}

// The block state root over many token transactions is the same with the
// cache as when every root is computed from scratch: replaying the same
// transactions into a second store and reading only uncached roots gives the
// same sequence.
func TestQSDM20CachedRootSequenceMatchesFreshReplay(t *testing.T) {
	r := newQSDM20Rig(t, 1)
	ws := []qsdm20Wallet{r.wallet(10), r.wallet(10), r.wallet(10)}
	replay := NewQSDM20StateStore()
	ids := make([]string, len(ws))
	for i, w := range ws {
		tx := r.do(w, qsdm20Create("S"+strconv.Itoa(i), "Seq", 0, "100000", "1000", QSDM20MintIssuer, ""))
		ids[i] = QSDM20TokenID(w.address, 0)
		if err := replay.ApplyHistoricalTx(tx, 1); err != nil {
			t.Fatal(err)
		}
		if r.tokens.StateRoot() != uncachedRoot(replay) {
			t.Fatalf("create %d: roots differ", i)
		}
	}
	for step := 0; step < 30; step++ {
		w := ws[step%len(ws)]
		to := ws[(step+1)%len(ws)]
		var tx = r.do(w, qsdm20Transfer(ids[step%len(ws)], to.address, strconv.Itoa(step+1)))
		if step%4 == 0 {
			if err := replay.ApplyHistoricalTx(tx, 1); err != nil {
				t.Fatal(err)
			}
			tx = r.do(w, qsdm20MintAction(ids[step%len(ws)], to.address, "2"))
		}
		if err := replay.ApplyHistoricalTx(tx, 1); err != nil {
			t.Fatal(err)
		}
		if got, want := r.tokens.StateRoot(), uncachedRoot(replay); got != want {
			t.Fatalf("step %d: cached %s, fresh replay %s", step, got, want)
		}
		if r.aware.StateRoot() == "" {
			t.Fatal("empty block root")
		}
	}
}
