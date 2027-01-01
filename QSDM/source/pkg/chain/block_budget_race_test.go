package chain

// Pool traffic while ProduceBlockLead runs (i8, CRITIC_GAPS item 2). On the
// lead path the txs a block tries stay in the mempool until the block is
// appended, so the pool and the producer share those *Tx while they are
// applied: Get and Pending hand the same pointers to readers, EvictStale and
// Remove can drop them mid-build, and the same signed tx can be added again
// while the first copy is applied. This test runs that traffic against 50
// blocks, on the production applier with QSDM-20 active, so token txs take
// the token path (signed creates apply, unsigned token txs fail there) while
// the token route's state check and the token reads run beside it. It is
// meant for -race (the detector sees any write to a shared tx or any
// unlocked pool or store access), and checks the block and pool invariants
// either way.

import (
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// i8RaceRegistry holds every tx the adders got into the pool.
type i8RaceRegistry struct {
	mu  sync.Mutex
	txs []*mempool.Tx
}

func (r *i8RaceRegistry) add(tx *mempool.Tx) {
	r.mu.Lock()
	r.txs = append(r.txs, tx)
	r.mu.Unlock()
}

// sample returns the latest n txs and n more picked at random.
func (r *i8RaceRegistry) sample(rng *rand.Rand, n int) []*mempool.Tx {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.txs) == 0 {
		return nil
	}
	start := len(r.txs) - n
	if start < 0 {
		start = 0
	}
	out := append([]*mempool.Tx(nil), r.txs[start:]...)
	for i := 0; i < n; i++ {
		out = append(out, r.txs[rng.Intn(len(r.txs))])
	}
	return out
}

func (r *i8RaceRegistry) all() []*mempool.Tx {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*mempool.Tx(nil), r.txs...)
}

// i8ReadTx reads every field of a pooled tx, as an API reader or a JSON
// encoder of a pending tx would.
func i8ReadTx(tx *mempool.Tx) int {
	n := mempool.EncodedSize(tx) + len(tx.Payload) + len(tx.Signature) + len(tx.PublicKey)
	if tx.AddedAt.IsZero() || tx.Fee < 0 || tx.Amount < 0 || tx.Nonce > 1<<40 || tx.GasLimit < 0 {
		n++
	}
	return n
}

func TestProduceBlockLeadUnderConcurrentPoolTraffic(t *testing.T) {
	const (
		blocks    = 50
		funded    = 6000
		creates   = 32 // signed creates among the token traffic
		tokenCap  = 40 // this test's contract cap for AddCapped and AddCappedFrom
		originCap = 3  // this test's per-origin cap for AddCappedFrom
	)
	// The production applier: QSDM-20 active from height 1, the token store
	// attached and the next block's height, as v2wiring sets them. A token tx
	// then takes the token path (VerifyQSDM20Tx, ApplyEconomicTxAtHeight):
	// the signed creates apply, and the unsigned token txs fail there.
	setQSDM20ActivationForTest(t, 1)
	accounts := NewAccountStore()
	accounts.Credit(MiningRewardFunderAddress, 1)
	for i := 0; i < funded; i++ {
		accounts.Credit(fmt.Sprintf("race-s%05d", i), 10)
	}
	pool := mempool.New(mempool.DefaultConfig())
	aware := NewEnrollmentAwareApplier(accounts, nil)
	tokens := NewQSDM20StateStore()
	bp := NewBlockProducer(pool, aware, DefaultProducerConfig())
	aware.SetQSDM20StateStore(tokens)
	aware.SetHeightFn(func() uint64 { return bp.TipHeight() + 1 })
	rs := NewReceiptStore()
	bp.SetAppendReceiptStore(rs)
	if _, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(0)}); err != nil {
		t.Fatalf("genesis: %v", err)
	}

	// Signed creates from funded wallets, fed to the AddCappedFrom adders
	// first (a refused one goes back in line), and a signed create that never
	// enters the pool, for the CheckQSDM20Tx reader.
	signedQ := make(chan *mempool.Tx, creates)
	signedIDs := map[string]bool{}
	for i := 0; i < creates; i++ {
		w := newQSDM20Wallet(t)
		accounts.Credit(w.address, 1)
		tx := w.signedTx(t, 0, QSDM20MinFeeDust, qsdm20Create(fmt.Sprintf("RACE%d", i), fmt.Sprintf("Race %d", i), 0, "1000", "1000", QSDM20MintNone, ""))
		signedIDs[tx.ID] = true
		signedQ <- tx
	}
	probeWallet := newQSDM20Wallet(t)
	accounts.Credit(probeWallet.address, 1)
	probe := probeWallet.signedTx(t, 0, QSDM20MinFeeDust, qsdm20Create("PROBE", "Probe", 0, "1000", "1000", QSDM20MintNone, ""))

	var (
		next                                   atomic.Int64 // sender index
		capRefused, originRefused, resubmitted atomic.Int64
		evicted, removed, reads, overCap, full atomic.Int64
		checks, tokenReads                     atomic.Int64
		unexpected                             sync.Map // error text -> true
		reg                                    i8RaceRegistry
		wg                                     sync.WaitGroup
	)
	stop := make(chan struct{})
	stopped := func() bool {
		select {
		case <-stop:
			return true
		default:
			return false
		}
	}
	// sender returns a fresh sender: funded with nonce 0, or (one in seven,
	// and once the funded ones are used) unfunded, so its tx fails.
	sender := func(i int64) string {
		if i%7 == 0 || i >= funded {
			return fmt.Sprintf("race-broke-%d", i)
		}
		return fmt.Sprintf("race-s%05d", i)
	}
	stale := time.Now().Add(-time.Hour) // older than MaxTxAge: EvictStale drops it
	tokenTx := func(i int64) *mempool.Tx {
		tx := &mempool.Tx{ID: fmt.Sprintf("race-token-%d", i), Sender: sender(i), Recipient: "race-sink", Amount: 0.001,
			Fee: DustToCell(QSDM20MinFeeDust + uint64(i%3)), ContractID: QSDM20ContractID, Payload: make([]byte, 64+i%512)}
		if i%5 == 0 {
			tx.AddedAt = stale
		}
		return tx
	}
	// note records an unexpected error. A full pool is not one: it only
	// refuses, as it would any burst.
	note := func(err error) {
		switch {
		case err == nil:
		case errors.Is(err, mempool.ErrMempoolFull):
			full.Add(1)
		default:
			unexpected.Store(err.Error(), true)
		}
	}
	run := func(seed int64, body func(rng *rand.Rand)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(seed))
			for !stopped() {
				body(rng)
				time.Sleep(100 * time.Microsecond)
			}
		}()
	}

	// AddCapped: token txs, the contract cap.
	for g := 0; g < 2; g++ {
		run(int64(10+g), func(*rand.Rand) {
			tx := tokenTx(next.Add(1))
			switch err := pool.AddCapped(tx, tokenCap); {
			case err == nil:
				reg.add(tx)
			case errors.Is(err, mempool.ErrContractQueueFull):
				capRefused.Add(1)
			default:
				note(err)
			}
		})
	}
	// AddCappedFrom: token txs from eight origins, the origin cap after the
	// contract cap. The signed creates go first.
	for g := 0; g < 2; g++ {
		run(int64(20+g), func(rng *rand.Rand) {
			var tx *mempool.Tx
			select {
			case tx = <-signedQ:
			default:
				tx = tokenTx(next.Add(1))
			}
			err := pool.AddCappedFrom(tx, tokenCap, fmt.Sprintf("198.51.100.%d", rng.Intn(8)), originCap)
			switch {
			case err == nil:
				reg.add(tx)
			case errors.Is(err, mempool.ErrContractQueueFull):
				capRefused.Add(1)
			case errors.Is(err, mempool.ErrOriginQueueFull):
				originRefused.Add(1)
			default:
				note(err)
			}
			if err != nil && signedIDs[tx.ID] {
				signedQ <- tx // a refused signed create goes back in line
			}
		})
	}
	// Add: plain transfers, some large (the byte budget binds), some from a
	// sender with two nonces, some already stale.
	run(30, func(*rand.Rand) {
		i := next.Add(1)
		tx := &mempool.Tx{ID: fmt.Sprintf("race-plain-%d", i), Sender: sender(i), Recipient: "race-sink", Amount: 0.001,
			Fee: 0.01 * float64(i%4)}
		if i%10 == 0 {
			tx.Payload = make([]byte, 16*1024)
		}
		if i%6 == 0 {
			tx.AddedAt = stale
		}
		txs := []*mempool.Tx{tx}
		if i%4 == 0 {
			second := *tx
			second.ID, second.Nonce, second.AddedAt = tx.ID+"-n1", 1, time.Time{}
			txs = append(txs, &second)
		}
		for _, tx := range txs {
			if err := pool.Add(tx); err != nil {
				note(err)
				continue
			}
			reg.add(tx)
		}
	})
	// Readers: the pointers Get and Pending hand out, read while the producer
	// applies them. A sampled snapshot never holds more token txs than the cap.
	for g := 0; g < 2; g++ {
		run(int64(40+g), func(rng *rand.Rand) {
			for _, want := range reg.sample(rng, 16) {
				if got, ok := pool.Get(want.ID); ok {
					reads.Add(int64(i8ReadTx(got)))
				}
				if r, ok := rs.Get(want.ID); ok && r.TxID != want.ID {
					note(fmt.Errorf("receipt %s under %s", r.TxID, want.ID))
				}
			}
			tokens := 0
			for _, c := range pool.Pending() {
				if c.Tx.ContractID == QSDM20ContractID {
					tokens++
				}
				if c.Size != mempool.EncodedSize(c.Tx) {
					note(fmt.Errorf("pending %s: size %d, encoded %d", c.Tx.ID, c.Size, mempool.EncodedSize(c.Tx)))
				}
			}
			if tokens > tokenCap {
				overCap.Add(1)
			}
			_ = pool.Size()
			_ = pool.Stats()
		})
	}
	// The token route's state check and the token reads, while blocks apply
	// token txs: the probe create never enters the pool, so it passes every
	// time.
	run(45, func(*rand.Rand) {
		if err := aware.CheckQSDM20Tx(probe); err != nil {
			note(fmt.Errorf("CheckQSDM20Tx of the probe create: %w", err))
		}
		checks.Add(1)
		n := len(tokens.LastStateRoot())
		for _, tok := range tokens.Tokens() {
			n += len(tok.ID) + len(tok.Symbol) + len(tok.Supply) + len(tok.Issuer)
		}
		tokenReads.Add(int64(n))
	})
	// EvictStale and Remove drop txs, also while a block is trying them.
	run(50, func(*rand.Rand) { evicted.Add(int64(pool.EvictStale())) })
	run(51, func(rng *rand.Rand) {
		if s := reg.sample(rng, 1); len(s) > 0 && rng.Intn(4) == 0 && pool.Remove(s[len(s)-1].ID) {
			removed.Add(1)
		}
	})
	// The same signed tx again, as a fresh copy, once it is out of the pool
	// without a receipt (evicted or removed, perhaps while a block applies it).
	run(52, func(rng *rand.Rand) {
		for _, tx := range reg.sample(rng, 4) {
			if _, pending := pool.Get(tx.ID); pending {
				continue
			}
			if _, done := rs.Get(tx.ID); done {
				continue
			}
			cp := *tx
			cp.AddedAt = time.Time{}
			var err error
			if cp.ContractID == QSDM20ContractID {
				err = pool.AddCapped(&cp, tokenCap)
			} else {
				err = pool.Add(&cp)
			}
			if err == nil {
				resubmitted.Add(1)
			}
		}
	})

	var chainBlocks []*Block
	appliedLeft := func(blk *Block) {
		for _, tx := range blk.Transactions[1:] {
			if got, ok := pool.Get(tx.ID); ok && got == tx {
				t.Errorf("block %d: %s is still pending after the block", blk.Height, tx.ID)
			}
		}
	}
	for h := uint64(1); h <= blocks; h++ {
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(h)})
		if err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("ProduceBlockLead at %d under pool traffic: %v", h, err)
		}
		appliedLeft(blk)
		chainBlocks = append(chainBlocks, blk)
		time.Sleep(2 * time.Millisecond)
	}
	close(stop)
	wg.Wait()

	// Drain what is left, with no traffic.
	for h := uint64(blocks + 1); pool.Size() > 0; h++ {
		if h > blocks+200 {
			t.Fatalf("the pool still holds %d txs after 200 quiet blocks", pool.Size())
		}
		blk, err := bp.ProduceBlockLead([]*mempool.Tx{i8Heartbeat(h)})
		if err != nil {
			t.Fatalf("ProduceBlockLead at %d (drain): %v", h, err)
		}
		appliedLeft(blk)
		chainBlocks = append(chainBlocks, blk)
	}

	var errs []string
	unexpected.Range(func(k, _ any) bool { errs = append(errs, k.(string)); return len(errs) < 8 })
	if len(errs) > 0 {
		t.Fatalf("unexpected pool or receipt errors: %q", errs)
	}
	if overCap.Load() != 0 {
		t.Fatalf("%d pending snapshots held more than %d token txs", overCap.Load(), tokenCap)
	}

	// Every block: the lead first, the caps, each tx ID in one block only and
	// its receipt the success at that height.
	inBlock := map[string]uint64{}
	perSender := map[string]uint64{}
	for _, blk := range chainBlocks {
		if blk.Transactions[0].ID != i8Heartbeat(blk.Height).ID {
			t.Fatalf("block %d starts with %s", blk.Height, blk.Transactions[0].ID)
		}
		tokens := 0
		for _, tx := range blk.Transactions[1:] {
			if h, dup := inBlock[tx.ID]; dup {
				t.Fatalf("%s is in blocks %d and %d", tx.ID, h, blk.Height)
			}
			inBlock[tx.ID] = blk.Height
			perSender[tx.Sender]++
			if tx.ContractID == QSDM20ContractID {
				tokens++
			}
			if r, ok := rs.Get(tx.ID); !ok || r.Status != ReceiptSuccess || r.BlockHeight != blk.Height {
				t.Fatalf("block %d tx %s: receipt %+v", blk.Height, tx.ID, r)
			}
		}
		if tokens > QSDM20MaxTxsPerBlock || i8PooledBytes(blk, 1) > BlockPoolTxBudgetBytes || len(blk.Transactions) > DefaultProducerConfig().MaxTxPerBlock {
			t.Fatalf("block %d: %d txs, %d token txs, %d pooled bytes", blk.Height, len(blk.Transactions), tokens, i8PooledBytes(blk, 1))
		}
		for _, r := range rs.GetByBlock(blk.Height) {
			if r.Status == ReceiptFailed && r.IndexInBlock < len(blk.Transactions) {
				t.Fatalf("failed receipt of %s inside block %d", r.TxID, blk.Height)
			}
		}
	}
	// A failed receipt names a tx in no block, and no sender applied a nonce
	// twice: its account nonce is the number of its txs in blocks.
	regd := reg.all()
	for _, tx := range regd {
		if r, ok := rs.Get(tx.ID); ok && r.Status == ReceiptFailed {
			if h, in := inBlock[tx.ID]; in {
				t.Fatalf("%s has a failed receipt and is in block %d", tx.ID, h)
			}
		}
		if acc, ok := accounts.Get(tx.Sender); ok && acc.Nonce != perSender[tx.Sender] {
			t.Fatalf("sender %s: nonce %d, %d txs in blocks", tx.Sender, acc.Nonce, perSender[tx.Sender])
		}
	}
	// The token path ran: the signed creates that are in blocks made one
	// token each, and every unsigned token tx failed in it (no block holds
	// one).
	signedIn := 0
	for id := range inBlock {
		switch {
		case signedIDs[id]:
			signedIn++
		case strings.HasPrefix(id, "race-token-"):
			t.Fatalf("the unsigned token tx %s applied", id)
		}
	}
	if signedIn == 0 || tokens.Count() != signedIn {
		t.Fatalf("%d signed creates in blocks, %d tokens in the store", signedIn, tokens.Count())
	}
	if checks.Load() == 0 || tokenReads.Load() == 0 {
		t.Fatalf("the token reader ran %d checks and read %d bytes", checks.Load(), tokenReads.Load())
	}

	// No (sender, nonce) slot leaked: with the pool empty, each token sender
	// whose tx never applied gets the slot again, whether its tx left through
	// its block (RemoveTxs), EvictStale or Remove. The pool checks no
	// balance, so unfunded senders are checked too.
	if pool.Size() != 0 || len(pool.Pending()) != 0 {
		t.Fatalf("pool %d after the drain", pool.Size())
	}
	slots := 0
	for _, tx := range regd {
		if tx.ContractID != QSDM20ContractID || perSender[tx.Sender] != 0 {
			continue
		}
		again := &mempool.Tx{ID: tx.ID + "-again", Sender: tx.Sender, Recipient: "race-sink", Fee: tx.Fee, ContractID: QSDM20ContractID}
		if err := pool.AddCapped(again, tokenCap); err != nil {
			t.Fatalf("slot of %s (nonce 0) after the drain: %v", tx.Sender, err)
		}
		pool.Remove(again.ID)
		slots++
	}

	if len(regd) < 500 || capRefused.Load() == 0 || originRefused.Load() == 0 || evicted.Load() == 0 || reads.Load() == 0 {
		t.Fatalf("too little traffic: %d added, %d cap and %d origin refusals, %d evicted, %d bytes read",
			len(regd), capRefused.Load(), originRefused.Load(), evicted.Load(), reads.Load())
	}
	t.Logf("%d blocks (%d under traffic), %d txs in blocks; %d added, %d resubmitted, %d evicted, %d removed; refusals: %d cap, %d origin, %d full pool; %d free slots checked; %d of %d signed creates applied, %d token state checks",
		len(chainBlocks), blocks, len(inBlock), len(regd), resubmitted.Load(), evicted.Load(), removed.Load(),
		capRefused.Load(), originRefused.Load(), full.Load(), slots, signedIn, creates, checks.Load())
}
