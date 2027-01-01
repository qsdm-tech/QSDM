package mempool

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// i8 (producer build "payouts first"): AddCapped, Pending, RemoveTxs and
// EncodedSize. The contract IDs are written out: pkg/chain imports this
// package, so its constants are out of reach here.
const (
	i8TokenContract = "qsdm/token/v1"
	i8PulseContract = "qsdm/pulse/v1"
)

func i8ContractTx(id, contract, sender string, nonce uint64, fee float64) *Tx {
	return &Tx{ID: id, Sender: sender, Recipient: "qsdm-i8-recipient", Amount: 0, Fee: fee, Nonce: nonce, ContractID: contract}
}

func TestAddCappedRefusesAboveContractMax(t *testing.T) {
	m := New(DefaultConfig())
	var mu sync.Mutex
	checked := map[string]int{}
	m.SetAdmissionChecker(func(tx *Tx) error {
		mu.Lock()
		defer mu.Unlock()
		checked[tx.ID]++
		return nil
	})
	for i := 0; i < 3; i++ {
		tx := i8ContractTx(fmt.Sprintf("token-%d", i), i8TokenContract, fmt.Sprintf("sender-%d", i), 0, 0.000001)
		if err := m.AddCapped(tx, 3); err != nil {
			t.Fatalf("token tx %d below the cap: %v", i, err)
		}
	}
	fourth := i8ContractTx("token-3", i8TokenContract, "sender-3", 0, 0.000001)
	if err := m.AddCapped(fourth, 3); !errors.Is(err, ErrContractQueueFull) {
		t.Fatalf("fourth token tx with max 3 = %v, want ErrContractQueueFull", err)
	}
	if n := checked[fourth.ID]; n != 0 {
		t.Fatalf("the admission checker ran %d times for a refused transaction", n)
	}
	if _, ok := m.Get(fourth.ID); ok || m.Size() != 3 {
		t.Fatalf("the refused transaction is pending (size %d)", m.Size())
	}

	// A duplicate and a taken sender nonce are reported first, as by Add.
	if err := m.AddCapped(i8ContractTx("token-0", i8TokenContract, "sender-0", 0, 0.000001), 3); !errors.Is(err, ErrDuplicateTx) {
		t.Fatalf("resubmitted pending tx = %v, want ErrDuplicateTx", err)
	}
	if err := m.AddCapped(i8ContractTx("token-0b", i8TokenContract, "sender-0", 0, 0.000001), 3); !errors.Is(err, ErrNonceAlreadyPending) {
		t.Fatalf("taken sender nonce = %v, want ErrNonceAlreadyPending", err)
	}

	// Another contract is not counted against the token queue.
	if err := m.AddCapped(i8ContractTx("pulse-0", i8PulseContract, "sender-p", 0, 0), 3); err != nil {
		t.Fatalf("PULSE tx refused by the token cap: %v", err)
	}

	// Removing one frees a slot.
	if !m.Remove("token-1") {
		t.Fatal("Remove token-1")
	}
	if err := m.AddCapped(fourth, 3); err != nil {
		t.Fatalf("token tx after a slot was freed: %v", err)
	}
	if n := checked[fourth.ID]; n != 1 {
		t.Fatalf("the admission checker ran %d times for the admitted transaction, want 1", n)
	}

	// Plain Add ignores any cap.
	if err := m.Add(i8ContractTx("token-4", i8TokenContract, "sender-4", 0, 0.000001)); err != nil {
		t.Fatalf("plain Add over the cap: %v", err)
	}
	m.mu.RLock()
	pendingTokens := m.countContractLocked(i8TokenContract)
	m.mu.RUnlock()
	if pendingTokens != 4 {
		t.Fatalf("token txs pending = %d, want 4", pendingTokens)
	}
	if err := m.AddCapped(i8ContractTx("token-5", i8TokenContract, "sender-5", 0, 0.000001), 0); err != nil {
		t.Fatalf("AddCapped with max 0 (no cap): %v", err)
	}
}

func TestAddCappedHoldsUnderConcurrency(t *testing.T) {
	m := New(DefaultConfig())
	const callers, max = 64, 10
	start := make(chan struct{})
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = m.AddCapped(i8ContractTx(fmt.Sprintf("token-%02d", i), i8TokenContract, fmt.Sprintf("sender-%02d", i), 0, 0.000001), max)
		}(i)
	}
	close(start)
	wg.Wait()
	admitted := 0
	for i, err := range errs {
		switch {
		case err == nil:
			admitted++
		case !errors.Is(err, ErrContractQueueFull):
			t.Fatalf("caller %d: %v, want nil or ErrContractQueueFull", i, err)
		}
	}
	if admitted != max || m.Size() != max {
		t.Fatalf("admitted %d, pool size %d; want exactly %d", admitted, m.Size(), max)
	}
}

// QSDM20MaxPendingTxsPerAddress:
// AddCappedFrom refuses a transaction once originMax transactions of its
// contract added from the same origin are pending. A duplicate, a taken
// sender nonce and a full contract queue are reported first, and the
// admission checker never runs for a refused transaction. Other origins,
// other contracts, origin "" and the transactions of Add and AddCapped do not
// count, and a slot frees whichever way a transaction leaves the pool.
func TestAddCappedFromRefusesAboveOriginMax(t *testing.T) {
	m := New(DefaultConfig())
	var mu sync.Mutex
	checked := map[string]int{}
	m.SetAdmissionChecker(func(tx *Tx) error {
		mu.Lock()
		defer mu.Unlock()
		checked[tx.ID]++
		return nil
	})
	const contractMax, originMax, visitor = 100, 2, "127.18.52.86"
	tok := func(id string) *Tx { return i8ContractTx(id, i8TokenContract, "sender-"+id, 0, 0.000001) }
	for i := 0; i < originMax; i++ {
		if err := m.AddCappedFrom(tok(fmt.Sprintf("v-%d", i)), contractMax, visitor, originMax); err != nil {
			t.Fatalf("token tx %d from the visitor below the cap: %v", i, err)
		}
	}
	third := tok("v-2")
	err := m.AddCappedFrom(third, contractMax, visitor, originMax)
	if !errors.Is(err, ErrOriginQueueFull) {
		t.Fatalf("third token tx from the visitor with max %d = %v, want ErrOriginQueueFull", originMax, err)
	}
	if strings.Contains(err.Error(), visitor) {
		t.Fatalf("the refusal names the origin: %v", err)
	}
	if n := checked[third.ID]; n != 0 {
		t.Fatalf("the admission checker ran %d times for a refused transaction", n)
	}
	if _, ok := m.Get(third.ID); ok || m.Size() != originMax {
		t.Fatalf("the refused transaction is pending (size %d)", m.Size())
	}

	// Reported first, as by AddCapped.
	if err := m.AddCappedFrom(tok("v-0"), contractMax, visitor, originMax); !errors.Is(err, ErrDuplicateTx) {
		t.Fatalf("resubmitted pending tx = %v, want ErrDuplicateTx", err)
	}
	sameNonce := i8ContractTx("v-0-again", i8TokenContract, "sender-v-0", 0, 0.000001)
	if err := m.AddCappedFrom(sameNonce, contractMax, visitor, originMax); !errors.Is(err, ErrNonceAlreadyPending) {
		t.Fatalf("taken sender nonce = %v, want ErrNonceAlreadyPending", err)
	}
	if err := m.AddCappedFrom(third, originMax, visitor, originMax); !errors.Is(err, ErrContractQueueFull) {
		t.Fatalf("full contract queue and full origin = %v, want ErrContractQueueFull", err)
	}

	// None of these count against the visitor.
	for _, add := range []struct {
		what string
		add  func() error
	}{
		{"another origin", func() error { return m.AddCappedFrom(tok("o-0"), contractMax, "127.40.7.200", originMax) }},
		{"another contract", func() error {
			return m.AddCappedFrom(i8ContractTx("pulse-0", i8PulseContract, "sender-pulse", 0, 0), contractMax, visitor, originMax)
		}},
		{"Add", func() error { return m.Add(tok("plain-0")) }},
		{"AddCapped", func() error { return m.AddCapped(tok("capped-0"), contractMax) }},
		{"no origin 1", func() error { return m.AddCappedFrom(tok("none-0"), contractMax, "", originMax) }},
		{"no origin 2", func() error { return m.AddCappedFrom(tok("none-1"), contractMax, "", originMax) }},
		{"no origin 3", func() error { return m.AddCappedFrom(tok("none-2"), contractMax, "", originMax) }},
		{"another origin, max 0", func() error { return m.AddCappedFrom(tok("o-1"), contractMax, "127.40.7.201", 0) }},
	} {
		if err := add.add(); err != nil {
			t.Fatalf("%s: %v", add.what, err)
		}
	}
	m.mu.RLock()
	fromVisitor := m.countOriginLocked(i8TokenContract, visitor)
	m.mu.RUnlock()
	if fromVisitor != originMax {
		t.Fatalf("token txs pending from the visitor = %d, want %d", fromVisitor, originMax)
	}
	if err := m.AddCappedFrom(third, contractMax, visitor, originMax); !errors.Is(err, ErrOriginQueueFull) {
		t.Fatalf("third from the visitor after the others = %v, want ErrOriginQueueFull", err)
	}

	// A slot frees when one leaves, by Remove, RemoveTxs or eviction.
	if !m.Remove("v-1") {
		t.Fatal("Remove v-1")
	}
	if err := m.AddCappedFrom(third, contractMax, visitor, originMax); err != nil {
		t.Fatalf("third from the visitor after Remove: %v", err)
	}
	if n := checked[third.ID]; n != 1 {
		t.Fatalf("the admission checker ran %d times for the admitted transaction, want 1", n)
	}
	next := tok("v-3")
	if err := m.AddCappedFrom(next, contractMax, visitor, originMax); !errors.Is(err, ErrOriginQueueFull) {
		t.Fatalf("visitor full again = %v, want ErrOriginQueueFull", err)
	}
	v0, _ := m.Get("v-0")
	if m.RemoveTxs([]*Tx{v0}) != 1 {
		t.Fatal("RemoveTxs v-0")
	}
	if err := m.AddCappedFrom(next, contractMax, visitor, originMax); err != nil {
		t.Fatalf("after RemoveTxs: %v", err)
	}
	stale := tok("v-stale")
	if err := m.AddCappedFrom(tok("v-4"), contractMax, visitor, originMax); !errors.Is(err, ErrOriginQueueFull) {
		t.Fatalf("visitor full again = %v, want ErrOriginQueueFull", err)
	}
	if !m.Remove("v-2") {
		t.Fatal("Remove v-2")
	}
	stale.AddedAt = time.Now().Add(-2 * DefaultConfig().MaxTxAge)
	if err := m.AddCappedFrom(stale, contractMax, visitor, originMax); err != nil {
		t.Fatalf("old tx from the visitor: %v", err)
	}
	if err := m.AddCappedFrom(tok("v-4"), contractMax, visitor, originMax); !errors.Is(err, ErrOriginQueueFull) {
		t.Fatalf("visitor full with an old tx = %v, want ErrOriginQueueFull", err)
	}
	if m.EvictStale() != 1 {
		t.Fatal("EvictStale did not evict the old tx")
	}
	if err := m.AddCappedFrom(tok("v-4"), contractMax, visitor, originMax); err != nil {
		t.Fatalf("after eviction: %v", err)
	}
}

// 64 concurrent callers from each of two origins: exactly originMax of each
// are admitted, so the count cannot be raced past.
func TestAddCappedFromHoldsUnderConcurrency(t *testing.T) {
	m := New(DefaultConfig())
	const callers, originMax = 64, 4
	origins := []string{"127.18.52.86", "127.40.7.200"}
	start := make(chan struct{})
	errs := make([]error, callers*len(origins))
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			id := fmt.Sprintf("token-%03d", i)
			errs[i] = m.AddCappedFrom(i8ContractTx(id, i8TokenContract, "sender-"+id, 0, 0.000001), 960, origins[i%len(origins)], originMax)
		}(i)
	}
	close(start)
	wg.Wait()
	admitted := map[string]int{}
	for i, err := range errs {
		switch {
		case err == nil:
			admitted[origins[i%len(origins)]]++
		case !errors.Is(err, ErrOriginQueueFull):
			t.Fatalf("caller %d: %v, want nil or ErrOriginQueueFull", i, err)
		}
	}
	for _, origin := range origins {
		if admitted[origin] != originMax {
			t.Fatalf("admitted %v, want exactly %d from each origin", admitted, originMax)
		}
	}
	if m.Size() != originMax*len(origins) {
		t.Fatalf("pool size %d, want %d", m.Size(), originMax*len(origins))
	}
}

func TestPendingSnapshotRemovesNothing(t *testing.T) {
	m := New(DefaultConfig())
	txs := []*Tx{
		i8ContractTx("first", i8TokenContract, "sender-a", 0, 1),
		i8ContractTx("second", i8TokenContract, "sender-b", 0, 3),
		i8ContractTx("third-with-a-longer-id", i8PulseContract, "sender-c", 0, 2),
	}
	for _, tx := range txs {
		if err := m.Add(tx); err != nil {
			t.Fatal(err)
		}
	}
	pending := m.Pending()
	if len(pending) != 3 || m.Size() != 3 {
		t.Fatalf("Pending returned %d, pool size %d; want 3 and 3", len(pending), m.Size())
	}
	byID := map[string]Candidate{}
	for _, c := range pending {
		byID[c.Tx.ID] = c
		raw, err := json.Marshal(c.Tx)
		if err != nil {
			t.Fatal(err)
		}
		if c.Size != len(raw) || c.Size != EncodedSize(c.Tx) {
			t.Fatalf("%s: Size %d, len(json.Marshal) %d", c.Tx.ID, c.Size, len(raw))
		}
	}
	for i, tx := range txs {
		c, ok := byID[tx.ID]
		if !ok || c.Tx != tx {
			t.Fatalf("Pending lost %s or returned a copy", tx.ID)
		}
		if i > 0 && !(byID[txs[i-1].ID].Seq < c.Seq) {
			t.Fatalf("Seq of %s (%d) is not after %s (%d)", tx.ID, c.Seq, txs[i-1].ID, byID[txs[i-1].ID].Seq)
		}
	}
	// Pending took nothing: Drain still returns all three, by fee.
	drained := m.Drain(10)
	if len(drained) != 3 || drained[0].ID != "second" || drained[1].ID != "third-with-a-longer-id" || drained[2].ID != "first" {
		t.Fatalf("Drain after Pending: %v", ids(drained))
	}
	if got := m.Pending(); len(got) != 0 {
		t.Fatalf("Pending of an empty pool: %d", len(got))
	}
	var nilPool *Mempool
	if nilPool.Pending() != nil || nilPool.RemoveTxs([]*Tx{txs[0]}) != 0 {
		t.Fatal("nil pool")
	}
}

func TestRemoveTxsDropsExactlyTheGivenTxs(t *testing.T) {
	m := New(DefaultConfig())
	a := i8ContractTx("tx-a", i8TokenContract, "sender-a", 7, 1)
	b := i8ContractTx("tx-b", i8TokenContract, "sender-b", 7, 2)
	c := i8ContractTx("tx-c", i8TokenContract, "sender-c", 7, 3)
	for _, tx := range []*Tx{a, b, c} {
		if err := m.Add(tx); err != nil {
			t.Fatal(err)
		}
	}
	bAddedAt := b.AddedAt
	if n := m.RemoveTxs([]*Tx{a, c}); n != 2 {
		t.Fatalf("RemoveTxs([a c]) = %d, want 2", n)
	}
	if m.Size() != 1 {
		t.Fatalf("size %d, want 1", m.Size())
	}
	for _, gone := range []string{"tx-a", "tx-c"} {
		if _, ok := m.Get(gone); ok {
			t.Fatalf("%s still pending", gone)
		}
	}
	got, ok := m.Get("tx-b")
	if !ok || got != b || !got.AddedAt.Equal(bAddedAt) {
		t.Fatalf("tx-b after RemoveTxs: %+v (ok %v)", got, ok)
	}
	// a's nonce slot is free again.
	if err := m.Add(i8ContractTx("tx-a2", i8TokenContract, "sender-a", 7, 1)); err != nil {
		t.Fatalf("a new tx at a's sender and nonce: %v", err)
	}
	// Another *Tx carrying b's ID is not b: nothing is dropped.
	impostor := i8ContractTx("tx-b", i8TokenContract, "sender-b", 7, 2)
	if n := m.RemoveTxs([]*Tx{impostor, nil}); n != 0 {
		t.Fatalf("RemoveTxs(impostor) = %d, want 0", n)
	}
	if got, ok := m.Get("tx-b"); !ok || got != b {
		t.Fatal("the impostor removed b")
	}
	// The heap is still ordered by fee.
	for i, fee := range []float64{5, 0.5, 4, 2.5} {
		if err := m.Add(i8ContractTx(fmt.Sprintf("tx-more-%d", i), i8TokenContract, fmt.Sprintf("sender-m%d", i), 0, fee)); err != nil {
			t.Fatal(err)
		}
	}
	if n := m.RemoveTxs([]*Tx{b}); n != 1 {
		t.Fatalf("RemoveTxs(b) = %d, want 1", n)
	}
	drained := m.Drain(10)
	for i := 1; i < len(drained); i++ {
		if drained[i-1].Fee < drained[i].Fee {
			t.Fatalf("heap order broken after RemoveTxs: %v", ids(drained))
		}
	}
	if len(drained) != 5 {
		t.Fatalf("drained %d, want 5: %v", len(drained), ids(drained))
	}
}

func TestEncodedSizeOfUnencodableTxIsZero(t *testing.T) {
	var zero float64
	tx := &Tx{ID: "nan", Amount: zero / zero, AddedAt: time.Unix(1, 0)}
	if got := EncodedSize(tx); got != 0 {
		t.Fatalf("EncodedSize of a NaN amount = %d, want 0", got)
	}
}

func ids(txs []*Tx) []string {
	out := make([]string, len(txs))
	for i, tx := range txs {
		out[i] = tx.ID
	}
	return out
}
