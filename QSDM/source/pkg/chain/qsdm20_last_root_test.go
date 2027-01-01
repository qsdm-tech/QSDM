package chain

import (
	"math/big"
	"strings"
	"testing"
	"time"
)

// i8PutToken sets a token straight into the store the way an apply does:
// under the write lock, through commitLocked.
func i8PutToken(s *QSDM20StateStore, id, holder string, units int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commitLocked(func() {
		s.tokens[id] = &qsdm20Token{
			id: id, symbol: "ROOT", name: "root token", decimals: 6, issuer: holder, mint: QSDM20MintNone,
			maxSupply: big.NewInt(1_000_000), minted: big.NewInt(units), burned: new(big.Int), createdHeight: 1,
			balances: map[string]*big.Int{holder: big.NewInt(units)},
		}
	})
}

// LastStateRoot serves the root StateRoot computed last and never takes the
// write lock: while a reader holds the store, StateRoot would block on the
// write lock to rehash, and LastStateRoot answers at once (launch audit
// finding 19).
func TestQSDM20LastStateRootNeedsNoWriteLock(t *testing.T) {
	fresh := NewQSDM20StateStore()
	if got, want := fresh.LastStateRoot(), NewQSDM20StateStore().StateRoot(); got != want || got == "" {
		t.Fatalf("fresh store: LastStateRoot %q, StateRoot %q", got, want)
	}

	s := NewQSDM20StateStore()
	holder := strings.Repeat("a", 64)
	i8PutToken(s, strings.Repeat("1", 64), holder, 10)
	r1 := s.StateRoot()
	if s.LastStateRoot() != r1 {
		t.Fatal("LastStateRoot differs from the root just computed")
	}
	i8PutToken(s, strings.Repeat("2", 64), holder, 20) // the root is stale now

	s.mu.RLock()
	last := make(chan string, 1)
	go func() { last <- s.LastStateRoot() }()
	select {
	case got := <-last:
		if got != r1 {
			s.mu.RUnlock()
			t.Fatalf("LastStateRoot %s, want the last computed root %s", got, r1)
		}
	case <-time.After(2 * time.Second):
		s.mu.RUnlock()
		t.Fatal("LastStateRoot blocked while a reader held the store")
	}
	// StateRoot must take the write lock to rehash, so it waits for the reader.
	fresher := make(chan string, 1)
	go func() { fresher <- s.StateRoot() }()
	select {
	case got := <-fresher:
		s.mu.RUnlock()
		t.Fatalf("StateRoot returned %s while a reader held the store", got)
	case <-time.After(50 * time.Millisecond):
	}
	s.mu.RUnlock()
	var r2 string
	select {
	case r2 = <-fresher:
	case <-time.After(5 * time.Second):
		t.Fatal("StateRoot did not finish once the reader let go")
	}
	if r2 == r1 || r2 != uncachedQSDM20Root(s) {
		t.Fatalf("StateRoot after the change %s (before %s)", r2, r1)
	}
	if got := s.LastStateRoot(); got != r2 {
		t.Fatalf("LastStateRoot %s after StateRoot computed %s", got, r2)
	}
	var nilStore *QSDM20StateStore
	if nilStore.LastStateRoot() != "" {
		t.Fatal("nil store")
	}
}

// uncachedQSDM20Root hashes the store's tokens without its cache.
func uncachedQSDM20Root(s *QSDM20StateStore) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.computeStateRootLocked()
}
