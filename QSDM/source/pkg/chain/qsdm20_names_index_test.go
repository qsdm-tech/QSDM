package chain

// Tests of the QSDM-20 name rule's state index (qsdm20NameIndex): it gives the
// same answer as a pass over every token after adds, undo, redo and a
// different branch of the same size, it is reused rather than rebuilt while
// the state only grows, and a check costs map reads, not a pass over the
// tokens.

import (
	"fmt"
	"math/rand"
	"testing"
	"time"
)

// namesTakenByScan is the rule's state lookup as a pass over every token: the
// reference the index must agree with.
func namesTakenByScan(s *QSDM20StateStore, symbol, name string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var symbolHit, nameHit *qsdm20Token
	for _, tok := range s.tokens {
		if tok == nil {
			continue
		}
		if qsdm20SameLook(symbol, tok.symbol) {
			if symbolHit == nil || tok.id < symbolHit.id {
				symbolHit = tok
			}
		} else if qsdm20SameLook(name, tok.name) {
			if nameHit == nil || tok.id < nameHit.id {
				nameHit = tok
			}
		}
	}
	if symbolHit != nil {
		return qsdm20TakenBy(symbol, name, qsdm20NamedToken{symbolHit.id, symbolHit.symbol, symbolHit.name})
	}
	if nameHit != nil {
		return qsdm20TakenBy(symbol, name, qsdm20NamedToken{nameHit.id, nameHit.symbol, nameHit.name})
	}
	return nil
}

func namesErrText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestQSDM20NameIndexAgreesWithAFullPass(t *testing.T) {
	rng := rand.New(rand.NewSource(20261206))
	// Few characters, many lookalikes, so most texts collide with some token.
	alphabet := []byte("Il1Oo0Ss5Bb8GDx .-")
	text := func(max int) string {
		b := make([]byte, rng.Intn(max+1))
		for i := range b {
			b[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return string(b)
	}
	next := 0
	add := func(s *QSDM20StateStore, n int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		for i := 0; i < n; i++ {
			next++
			// Ids in random order, so the lowest id is not the first added.
			id := fmt.Sprintf("tok-%06d-%d", rng.Intn(1000000), next)
			s.tokens[id] = &qsdm20Token{id: id, symbol: text(4), name: text(6)}
		}
	}
	queries := 0
	agree := func(s *QSDM20StateStore, when string) {
		t.Helper()
		for i := 0; i < 150; i++ {
			sym, name := text(4), text(6)
			got, want := namesErrText(s.qsdm20NameTaken(sym, name)), namesErrText(namesTakenByScan(s, sym, name))
			if got != want {
				t.Fatalf("%s: %q/%q: index says %q, a full pass %q", when, sym, name, got, want)
			}
			queries++
		}
	}

	s := NewQSDM20StateStore()
	agree(s, "empty")
	var snaps []ChainReplayApplier
	for round := 0; round < 60; round++ {
		add(s, 1+rng.Intn(25))
		agree(s, fmt.Sprintf("round %d after adds", round))
		snaps = append(snaps, s.ChainReplayClone())
		switch rng.Intn(4) {
		case 0: // undo to an earlier state
			if err := s.RestoreFromChainReplay(snaps[rng.Intn(len(snaps))]); err != nil {
				t.Fatal(err)
			}
			agree(s, fmt.Sprintf("round %d after an undo", round))
		case 1: // another branch with exactly as many tokens
			base := s.ChainReplayClone()
			n := 1 + rng.Intn(10)
			add(s, n)
			agree(s, fmt.Sprintf("round %d on branch A", round))
			other := NewQSDM20StateStore()
			if err := other.RestoreFromChainReplay(base); err != nil {
				t.Fatal(err)
			}
			add(other, n)
			if err := s.RestoreFromChainReplay(other); err != nil {
				t.Fatal(err)
			}
			agree(s, fmt.Sprintf("round %d on branch B of the same size", round))
		}
	}
	t.Logf("%d tokens at the end, %d lookups agreed", len(s.tokens), queries)

	// A nil entry (never made by the applier) is skipped by both.
	s.tokens["tok-nil"] = nil
	agree(s, "with a nil entry")
}

// The index is built once and then kept while the state only grows; a restore
// puts another map in place and the index is built again.
func TestQSDM20NameIndexIsReused(t *testing.T) {
	s := namesStore([2]string{"GOLD", "Gold"})
	_ = s.qsdm20NameTaken("X", "y")
	first := s.names
	if first == nil {
		t.Fatal("no index after a lookup")
	}
	_ = s.qsdm20NameTaken("X", "y")
	if s.names != first {
		t.Fatal("an unchanged state built the index again")
	}
	s.tokens["tok-BALL"] = &qsdm20Token{id: "tok-BALL", symbol: "BALL", name: "Ball"}
	namesWant(t, "a token added after the index", s.qsdm20NameTaken("ZZ", "BaII"), "name looks the same as token tok-BALL's name Ball")
	if s.names != first {
		t.Fatal("a grown state built the index again instead of adding to it")
	}
	if err := s.RestoreFromChainReplay(namesStore([2]string{"BOND", "Bond"})); err != nil {
		t.Fatal(err)
	}
	namesWant(t, "after a restore, the old token", s.qsdm20NameTaken("BALL", "z"), "")
	namesWant(t, "after a restore, the new token", s.qsdm20NameTaken("8OND", "z"), "symbol looks the same as token tok-BOND's symbol BOND")
	if s.names == first {
		t.Fatal("a restored state kept the old index")
	}
}

// A check costs map reads: at 200,000 tokens, 2,000 checks take far less than
// a single pass over the tokens per check would (about 1 µs per token, so
// about 0.2 s per check and 400 s for 2,000). The bound is loose so a slow
// machine does not fail it.
func TestQSDM20NameIndexCheckIsCheap(t *testing.T) {
	if testing.Short() {
		t.Skip("builds 200,000 tokens")
	}
	s := NewQSDM20StateStore()
	for i := 0; i < 200000; i++ {
		id := fmt.Sprintf("tok-%07d", i)
		s.tokens[id] = &qsdm20Token{id: id, symbol: fmt.Sprintf("S%d", i), name: fmt.Sprintf("Name %d", i)}
	}
	_ = s.qsdm20NameTaken("FIRST", "build") // builds the index
	start := time.Now()
	for i := 0; i < 2000; i++ {
		if err := s.qsdm20NameTaken(fmt.Sprintf("NEW%d", i), fmt.Sprintf("Fresh %d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("2,000 checks at 200,000 tokens took %v", took)
	} else {
		t.Logf("2,000 checks at 200,000 tokens: %v", took)
	}
	namesWant(t, "a lookalike among 200,000", s.qsdm20NameTaken("55", "x"), "symbol looks the same as token tok-0000005's symbol S5")
}

func BenchmarkQSDM20NameTaken(b *testing.B) {
	for _, n := range []int{1000, 100000, 1000000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s := NewQSDM20StateStore()
			for i := 0; i < n; i++ {
				id := fmt.Sprintf("tok-%07d", i)
				s.tokens[id] = &qsdm20Token{id: id, symbol: fmt.Sprintf("S%d", i), name: fmt.Sprintf("Name %d", i)}
			}
			_ = s.qsdm20NameTaken("FIRST", "build")
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = s.qsdm20NameTaken("NEWSYM", "Fresh name")
			}
		})
	}
}

// BenchmarkQSDM20NameIndexCatchUp: one token added, then one check, at
// 1,000,000 tokens. The check finds the new token with one pass over the map
// (no keys worked out again for the old tokens); this happens once per change
// of the state, not once per check.
func BenchmarkQSDM20NameIndexCatchUp(b *testing.B) {
	s := NewQSDM20StateStore()
	for i := 0; i < 1000000; i++ {
		id := fmt.Sprintf("tok-%07d", i)
		s.tokens[id] = &qsdm20Token{id: id, symbol: fmt.Sprintf("S%d", i), name: fmt.Sprintf("Name %d", i)}
	}
	_ = s.qsdm20NameTaken("FIRST", "build")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("new-%07d", i)
		s.tokens[id] = &qsdm20Token{id: id, symbol: fmt.Sprintf("N%d", i), name: fmt.Sprintf("New %d", i)}
		_ = s.qsdm20NameTaken("NEWSYM", "Fresh name")
	}
}
