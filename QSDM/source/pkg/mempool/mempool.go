package mempool

import (
	"container/heap"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Tx represents a transaction in the mempool.
type Tx struct {
	ID        string
	Sender    string
	Recipient string
	Amount    float64
	Fee       float64
	GasLimit  int64
	Nonce     uint64
	Payload   []byte
	// ContractID is an optional hint for contract-scoped transfers or traces; it does not affect
	// AccountStore balance logic but is included in chain.TxSigningHashV2 (always; "" is a
	// zero-length field) and copied to TxReceipt.
	ContractID string `json:"contract_id,omitempty"`
	// Signature and PublicKey authenticate contract-specific envelopes that
	// opt into signed mempool transactions (currently miner enrollment v2).
	Signature string `json:"signature,omitempty"`
	PublicKey string `json:"public_key,omitempty"`
	AddedAt   time.Time
}

// priority returns the ordering key (higher = processed first).
func (t *Tx) priority() float64 { return t.Fee }

var (
	ErrMempoolFull         = errors.New("mempool is full")
	ErrDuplicateTx         = errors.New("transaction already in mempool")
	ErrNonceAlreadyPending = errors.New("sender nonce already pending in mempool")
	ErrTxNotFound          = errors.New("transaction not found")
)

// Config for the mempool.
type Config struct {
	MaxSize       int           // maximum number of pending transactions
	MaxTxAge      time.Duration // evict transactions older than this
	EvictInterval time.Duration // how often to run eviction sweep
}

// DefaultConfig returns a sensible default config.
func DefaultConfig() Config {
	return Config{
		MaxSize:       10000,
		MaxTxAge:      30 * time.Minute,
		EvictInterval: 15 * time.Second,
	}
}

// Mempool is a fee-ordered priority queue of pending transactions.
type Mempool struct {
	mu     sync.RWMutex
	pq     txPQ
	index  map[string]int // tx ID -> position in pq (managed by heap interface)
	lookup map[string]*Tx // tx ID -> *Tx for O(1) retrieval
	// senderNonces prevents two transaction IDs from competing for the same
	// consensus nonce. Without this guard both can be admitted, but only one
	// can ever apply, making block contents dependent on heap tie ordering.
	senderNonces map[string]map[uint64]string
	bySender     map[string]map[string]*Tx // sender -> tx ID -> *Tx, for SenderTxs
	cfg          Config
	admitErr     func(*Tx) error // optional admission gate (e.g. POL); if non-nil, Add returns its error
	// conflictKeys, when set, names a transaction's conflict keys
	// (SetConflictKeys). Each entry keeps the keys it got when the pool
	// took it, so they leave with the entry. Guarded by mu.
	conflictKeys func(*Tx) []string
	// seq counts admissions (Add, AddCapped, AddCappedFrom and
	// RestoreTransactions); each entry keeps the value it got. It records the
	// admission order, which breaks exact ties in the block order
	// (chain/block_budget.go). Guarded by mu.
	seq    uint64
	stopCh chan struct{}
	wg     sync.WaitGroup
}

// New creates a mempool with the given config.
func New(cfg Config) *Mempool {
	if cfg.MaxSize <= 0 {
		cfg.MaxSize = 10000
	}
	if cfg.MaxTxAge <= 0 {
		cfg.MaxTxAge = 30 * time.Minute
	}
	if cfg.EvictInterval <= 0 {
		cfg.EvictInterval = 15 * time.Second
	}
	m := &Mempool{
		pq:           make(txPQ, 0, 256),
		index:        make(map[string]int),
		lookup:       make(map[string]*Tx),
		senderNonces: make(map[string]map[uint64]string),
		bySender:     make(map[string]map[string]*Tx),
		cfg:          cfg,
		stopCh:       make(chan struct{}),
	}
	heap.Init(&m.pq)
	return m
}

// SetAdmissionChecker sets an optional callback invoked at the start of Add before the tx is accepted.
// Returning a non-nil error rejects the transaction (tx is not stored).
func (m *Mempool) SetAdmissionChecker(fn func(*Tx) error) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.admitErr = fn
}

// ErrConflictPending: the pool refused a transaction because one of its
// conflict keys is a key of a transaction already pending (SetConflictKeys).
var ErrConflictPending = errors.New("mempool: a pending transaction has the same conflict key")

// SetConflictKeys sets an optional function that names a transaction's
// conflict keys. Add, AddCapped and AddCappedFrom call it once the admission
// checker has passed, and refuse a transaction with ErrConflictPending when
// a transaction already pending has one of the same keys. The check is a
// scan under the pool lock, so concurrent callers cannot get past it
// together, and the keys leave the pool with their entry, whatever way it
// leaves. RestoreTransactions records keys but refuses nothing. The function
// runs under the pool lock: it must not call the pool. nil turns it off.
// (The QSDM-20 name rule uses it: chain.QSDM20NameConflictKeys.)
func (m *Mempool) SetConflictKeys(fn func(*Tx) []string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.conflictKeys = fn
}

// keysOfLocked returns tx's conflict keys, or nil without a key function.
func (m *Mempool) keysOfLocked(tx *Tx) []string {
	if m.conflictKeys == nil {
		return nil
	}
	return m.conflictKeys(tx)
}

// conflictLocked returns the ID of a pending transaction that has one of
// keys.
func (m *Mempool) conflictLocked(keys []string) (string, bool) {
	if len(keys) == 0 {
		return "", false
	}
	for _, e := range m.pq {
		for _, have := range e.keys {
			for _, k := range keys {
				if have == k {
					return e.tx.ID, true
				}
			}
		}
	}
	return "", false
}

// Start begins background eviction of stale transactions.
func (m *Mempool) Start() {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(m.cfg.EvictInterval)
		defer ticker.Stop()
		for {
			select {
			case <-m.stopCh:
				return
			case <-ticker.C:
				m.EvictStale()
			}
		}
	}()
}

// Stop halts background eviction.
func (m *Mempool) Stop() {
	close(m.stopCh)
	m.wg.Wait()
}

// ErrContractQueueFull: AddCapped refused tx because its contract already
// has contractMax transactions pending.
var ErrContractQueueFull = errors.New("mempool: contract queue is full")

// ErrOriginQueueFull: AddCappedFrom refused tx because originMax
// transactions of its contract added from the same origin are pending.
var ErrOriginQueueFull = errors.New("mempool: origin queue is full")

// Add inserts a transaction. If the pool is full, evicts the lowest-fee tx if the new one pays more.
func (m *Mempool) Add(tx *Tx) error { return m.add(tx, 0, "", 0) }

// AddCapped is Add with one more refusal: when contractMax > 0 and the pool
// already holds contractMax transactions of tx.ContractID, it returns
// ErrContractQueueFull. The count is taken under the pool lock, so
// concurrent callers cannot get past it together. A duplicate or a taken
// sender nonce is reported first, as by Add, and the admission checker
// never runs for a refused transaction.
func (m *Mempool) AddCapped(tx *Tx, contractMax int) error { return m.add(tx, contractMax, "", 0) }

// AddCappedFrom is AddCapped with one more refusal, checked after the
// contract count: when origin is not "" and originMax > 0, and the pool
// already holds originMax transactions of tx.ContractID added from origin,
// it returns ErrOriginQueueFull. origin is the caller's name for where tx
// came from (the token submit route passes the client address); the pool
// keeps it with the entry until tx leaves. Like the contract count, the
// origin count is a scan under the pool lock, so it cannot drift and
// concurrent callers cannot get past it together. Add, AddCapped and
// RestoreTransactions record no origin, so their transactions never count
// against one.
func (m *Mempool) AddCappedFrom(tx *Tx, contractMax int, origin string, originMax int) error {
	return m.add(tx, contractMax, origin, originMax)
}

// add is Add, AddCapped when contractMax > 0, and AddCappedFrom when origin
// is not "" and originMax > 0.
func (m *Mempool) add(tx *Tx, contractMax int, origin string, originMax int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.lookup[tx.ID]; exists {
		return ErrDuplicateTx
	}
	if existingID, exists := m.pendingNonceLocked(tx); exists {
		return fmt.Errorf("%w: sender=%s nonce=%d tx_id=%s", ErrNonceAlreadyPending, tx.Sender, tx.Nonce, existingID)
	}
	if contractMax > 0 && m.countContractLocked(tx.ContractID) >= contractMax {
		return fmt.Errorf("%w: %d %s transactions pending", ErrContractQueueFull, contractMax, tx.ContractID)
	}
	if originMax > 0 && origin != "" && m.countOriginLocked(tx.ContractID, origin) >= originMax {
		return fmt.Errorf("%w: %d %s transactions pending from one origin", ErrOriginQueueFull, originMax, tx.ContractID)
	}

	if m.admitErr != nil {
		if err := m.admitErr(tx); err != nil {
			return err
		}
	}

	keys := m.keysOfLocked(tx)
	if id, taken := m.conflictLocked(keys); taken {
		return fmt.Errorf("%w: tx_id=%s", ErrConflictPending, id)
	}

	if tx.AddedAt.IsZero() {
		tx.AddedAt = time.Now()
	}

	if len(m.pq) >= m.cfg.MaxSize {
		// In a max-heap the minimum is among the leaf nodes (second half)
		minIdx := len(m.pq) / 2
		for i := minIdx + 1; i < len(m.pq); i++ {
			if m.pq[i].tx.priority() < m.pq[minIdx].tx.priority() {
				minIdx = i
			}
		}
		lowest := m.pq[minIdx].tx
		if tx.priority() <= lowest.priority() {
			return fmt.Errorf("%w: minimum fee is %.8f", ErrMempoolFull, lowest.priority())
		}
		m.removeLocked(lowest.ID)
	}

	m.seq++
	entry := &txEntry{tx: tx, index: -1, size: EncodedSize(tx), seq: m.seq, origin: origin, keys: keys}
	heap.Push(&m.pq, entry)
	m.lookup[tx.ID] = tx
	m.trackNonceLocked(tx)

	return nil
}

// countContractLocked counts pending transactions of contractID (at most
// MaxSize map entries). It keeps no counter, so it cannot drift.
func (m *Mempool) countContractLocked(contractID string) int {
	n := 0
	for _, p := range m.lookup {
		if p.ContractID == contractID {
			n++
		}
	}
	return n
}

// countOriginLocked counts pending transactions of contractID added from
// origin (at most MaxSize entries). Like countContractLocked it keeps no
// counter, so it cannot drift.
func (m *Mempool) countOriginLocked(contractID, origin string) int {
	n := 0
	for _, e := range m.pq {
		if e.origin == origin && e.tx.ContractID == contractID {
			n++
		}
	}
	return n
}

// RestoreTransactions re-inserts transactions after a failed speculative block build.
// It bypasses the admission checker so txs can return to the pool even when extension gates apply.
func (m *Mempool) RestoreTransactions(txs []*Tx) {
	if m == nil || len(txs) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, tx := range txs {
		if tx == nil {
			continue
		}
		if _, exists := m.lookup[tx.ID]; exists {
			continue
		}
		if _, exists := m.pendingNonceLocked(tx); exists {
			continue
		}
		if tx.AddedAt.IsZero() {
			tx.AddedAt = time.Now()
		}
		if len(m.pq) >= m.cfg.MaxSize {
			minIdx := len(m.pq) / 2
			for i := minIdx + 1; i < len(m.pq); i++ {
				if m.pq[i].tx.priority() < m.pq[minIdx].tx.priority() {
					minIdx = i
				}
			}
			lowest := m.pq[minIdx].tx
			if tx.priority() <= lowest.priority() {
				continue
			}
			m.removeLocked(lowest.ID)
		}
		m.seq++
		entry := &txEntry{tx: tx, index: -1, size: EncodedSize(tx), seq: m.seq, keys: m.keysOfLocked(tx)}
		heap.Push(&m.pq, entry)
		m.lookup[tx.ID] = tx
		m.trackNonceLocked(tx)
	}
}

// Pop removes and returns the highest-priority transaction.
func (m *Mempool) Pop() (*Tx, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pq) == 0 {
		return nil, false
	}
	entry := heap.Pop(&m.pq).(*txEntry)
	delete(m.lookup, entry.tx.ID)
	m.untrackNonceLocked(entry.tx)
	return entry.tx, true
}

// Peek returns the highest-priority tx without removing it.
func (m *Mempool) Peek() (*Tx, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.pq) == 0 {
		return nil, false
	}
	return m.pq[0].tx, true
}

// Get returns a transaction by ID.
func (m *Mempool) Get(id string) (*Tx, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tx, ok := m.lookup[id]
	return tx, ok
}

// Remove drops a specific transaction (e.g. after inclusion in a block).
func (m *Mempool) Remove(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.removeLocked(id)
}

func (m *Mempool) removeLocked(id string) bool {
	if _, ok := m.lookup[id]; !ok {
		return false
	}
	for i, e := range m.pq {
		if e.tx.ID == id {
			heap.Remove(&m.pq, i)
			delete(m.lookup, id)
			m.untrackNonceLocked(e.tx)
			return true
		}
	}
	if tx, ok := m.lookup[id]; ok {
		m.untrackNonceLocked(tx)
	}
	delete(m.lookup, id)
	return false
}

func (m *Mempool) pendingNonceLocked(tx *Tx) (string, bool) {
	if !tracksConsensusNonce(tx) {
		return "", false
	}
	byNonce := m.senderNonces[tx.Sender]
	if byNonce == nil {
		return "", false
	}
	id, ok := byNonce[tx.Nonce]
	return id, ok
}

// SenderTxs returns the transactions the pool holds from one sender, in no
// particular order. The caller must not change them.
func (m *Mempool) SenderTxs(sender string) []*Tx {
	m.mu.RLock()
	defer m.mu.RUnlock()
	txs := make([]*Tx, 0, len(m.bySender[sender]))
	for _, tx := range m.bySender[sender] {
		txs = append(txs, tx)
	}
	return txs
}

func (m *Mempool) trackNonceLocked(tx *Tx) {
	byID := m.bySender[tx.Sender]
	if byID == nil {
		byID = make(map[string]*Tx)
		m.bySender[tx.Sender] = byID
	}
	byID[tx.ID] = tx
	if !tracksConsensusNonce(tx) {
		return
	}
	byNonce := m.senderNonces[tx.Sender]
	if byNonce == nil {
		byNonce = make(map[uint64]string)
		m.senderNonces[tx.Sender] = byNonce
	}
	byNonce[tx.Nonce] = tx.ID
}

func (m *Mempool) untrackNonceLocked(tx *Tx) {
	if byID := m.bySender[tx.Sender]; byID != nil {
		delete(byID, tx.ID)
		if len(byID) == 0 {
			delete(m.bySender, tx.Sender)
		}
	}
	if !tracksConsensusNonce(tx) {
		return
	}
	byNonce := m.senderNonces[tx.Sender]
	if byNonce == nil || byNonce[tx.Nonce] != tx.ID {
		return
	}
	delete(byNonce, tx.Nonce)
	if len(byNonce) == 0 {
		delete(m.senderNonces, tx.Sender)
	}
}

func tracksConsensusNonce(tx *Tx) bool {
	// Legacy untyped mempool entries predate account-level nonce admission and
	// many test/compatibility callers leave Nonce at zero. Contract-tagged
	// economic actions are the consensus surface that must never compete for
	// one sender nonce.
	return tx != nil && tx.Sender != "" && tx.ContractID != ""
}

// Size returns the number of pending transactions.
func (m *Mempool) Size() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.pq)
}

// EvictStale removes transactions older than MaxTxAge.
func (m *Mempool) EvictStale() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := time.Now().Add(-m.cfg.MaxTxAge)
	var stale []string
	for id, tx := range m.lookup {
		if tx.AddedAt.Before(cutoff) {
			stale = append(stale, id)
		}
	}
	for _, id := range stale {
		m.removeLocked(id)
	}
	return len(stale)
}

// Drain returns up to `max` highest-priority transactions in order.
func (m *Mempool) Drain(max int) []*Tx {
	m.mu.Lock()
	defer m.mu.Unlock()
	if max <= 0 || len(m.pq) == 0 {
		return nil
	}
	n := max
	if n > len(m.pq) {
		n = len(m.pq)
	}
	result := make([]*Tx, 0, n)
	for i := 0; i < n; i++ {
		entry := heap.Pop(&m.pq).(*txEntry)
		delete(m.lookup, entry.tx.ID)
		m.untrackNonceLocked(entry.tx)
		result = append(result, entry.tx)
	}
	return result
}

// Stats returns mempool statistics.
func (m *Mempool) Stats() map[string]interface{} {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var topFee float64
	if len(m.pq) > 0 {
		topFee = m.pq[0].tx.Fee
	}
	return map[string]interface{}{
		"size":     len(m.pq),
		"max_size": m.cfg.MaxSize,
		"top_fee":  topFee,
	}
}

// Candidate is a pending transaction as block production sees it: Size is
// EncodedSize(Tx), computed once when the pool took it; Seq orders
// admissions (lower is earlier).
type Candidate struct {
	Tx   *Tx
	Size int
	Seq  uint64
}

// Pending returns every pending transaction, in no particular order. It
// removes nothing.
func (m *Mempool) Pending() []Candidate {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Candidate, 0, len(m.pq))
	for _, e := range m.pq {
		out = append(out, Candidate{Tx: e.tx, Size: e.size, Seq: e.seq})
	}
	return out
}

// RemoveTxs drops each of txs that is still pending (the same *Tx, not just
// the same ID) in one pass over the pool, and returns how many it dropped.
func (m *Mempool) RemoveTxs(txs []*Tx) int {
	if m == nil || len(txs) == 0 {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	drop := make(map[*Tx]struct{}, len(txs))
	for _, tx := range txs {
		if tx != nil && m.lookup[tx.ID] == tx {
			drop[tx] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return 0
	}
	kept := m.pq[:0]
	for _, e := range m.pq {
		if _, ok := drop[e.tx]; !ok {
			kept = append(kept, e)
		}
	}
	for i := len(kept); i < len(m.pq); i++ {
		m.pq[i] = nil
	}
	m.pq = kept
	for i, e := range m.pq {
		e.index = i
	}
	heap.Init(&m.pq)
	for tx := range drop {
		delete(m.lookup, tx.ID)
		m.untrackNonceLocked(tx)
	}
	return len(drop)
}

// EncodedSize is len(json.Marshal(tx)): exactly the bytes tx takes inside a
// block's JSON (a chain.Block encodes its transactions the same way), not
// counting the separating comma. It is 0 when tx cannot be encoded (a
// non-finite amount or fee); block production then tries the tx and the
// tx rules refuse it, as before.
func EncodedSize(tx *Tx) int {
	b, err := json.Marshal(tx)
	if err != nil {
		return 0
	}
	return len(b)
}

// --- priority queue internals ---

type txEntry struct {
	tx     *Tx
	index  int
	size   int      // EncodedSize(tx), set when the pool took tx
	seq    uint64   // admission order (Mempool.seq)
	origin string   // AddCappedFrom's origin; "" for every other way in
	keys   []string // conflict keys (SetConflictKeys), set when the pool took tx
}

type txPQ []*txEntry

func (pq txPQ) Len() int           { return len(pq) }
func (pq txPQ) Less(i, j int) bool { return pq[i].tx.priority() > pq[j].tx.priority() } // max-heap by fee
func (pq txPQ) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}
func (pq *txPQ) Push(x interface{}) {
	entry := x.(*txEntry)
	entry.index = len(*pq)
	*pq = append(*pq, entry)
}
func (pq *txPQ) Pop() interface{} {
	old := *pq
	n := len(old)
	entry := old[n-1]
	old[n-1] = nil
	entry.index = -1
	*pq = old[:n-1]
	return entry
}
