package blockdriver

// Payouts through a flood with the real legacy-mining ledger and guard (i8,
// CRITIC_GAPS item 3). The driver ticks 40 times on a real BlockProducer with
// the real PayoutLedger, CanaryGuard and SQLite store of a version 2 public
// config (S7-S14 by legacymining.Reconcile, S16 by Activate). Proofs are
// accepted and enqueued before every tick, so payouts are due at every tick,
// and before every tick the pool is topped up to 1,000 failing token txs and
// 600 fee-paying wallet transfers. The guard's clock moves one block period
// per tick, so the run crosses both FREEZE thresholds many times over: 40
// ticks against StallSeals (30) and 400 s against NoSealTimeout (60 s).
//
// The test uses only what the block driver, the ledger and the producer
// offered before i8 (no ProduceBlockLead, no budget constants), so the same
// file runs against the pre-i8 producer path for the red check.

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
)

const (
	rlfTicks      = 40   // more than legacymining.StallSeals
	rlfTokenFlood = 1000 // failing token txs pending before every tick
	rlfXferFlood  = 600  // fee-paying wallet transfers pending before every tick
	rlfOwners     = 6    // enrolled owners (miner addresses)
	rlfPerTick    = 3    // proofs accepted before every tick, one each for three owners
	// rlfMinPerBlock is the load every sealed block must show: at least this
	// many failed attempts and this many applied transfers.
	rlfMinPerBlock = 100
)

// rlfClock is the guard's clock. Each tick moves it by DefaultPeriod.
type rlfClock struct{ ns atomic.Int64 }

func (c *rlfClock) Now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *rlfClock) Advance(d time.Duration) { c.ns.Add(int64(d)) }

// rlfEnrollments is the version 2 guard's enrollment view: every owner's node
// is active and fully bonded. The payout path never reads it.
type rlfEnrollments struct {
	nodes map[string]legacymining.EnrollmentInfo
}

func (v rlfEnrollments) Lookup(node string) (legacymining.EnrollmentInfo, bool) {
	e, ok := v.nodes[node]
	return e, ok
}

func (v rlfEnrollments) OwnerNodes(owner string) []legacymining.EnrollmentInfo {
	var out []legacymining.EnrollmentInfo
	for _, e := range v.nodes {
		if e.Owner == owner {
			out = append(out, e)
		}
	}
	return out
}

// rlfClaim is one accepted proof: its owner and the height of the block the
// tick after its acceptance seals.
type rlfClaim struct {
	owner string
	due   uint64
}

type rlfWorld struct {
	t      *testing.T
	legacy string
	clock  *rlfClock
	hash   legacymining.ConfigHash

	accounts *chain.AccountStore
	pool     *mempool.Mempool
	bp       *chain.BlockProducer
	receipts *chain.ReceiptStore
	store    *legacymining.SQLiteStore
	guard    *legacymining.CanaryGuard
	ledger   *legacymining.PayoutLedger
	d        *Driver

	localSeal atomic.Bool
	mu        sync.Mutex
	failStops []string
	hookErrs  []string

	owners  []string
	nodes   []string
	senders []string // funded wallet-transfer senders
	seq     uint64   // accepted proofs
	tokens  int      // failing token txs made
	claims  map[legacymining.ProofID]rlfClaim

	tokenPending []string          // IDs of failing token txs added
	xferPending  map[string]string // sender -> ID of its transfer added
}

func (w *rlfWorld) failStop(code int, cause string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failStops = append(w.failStops, fmt.Sprintf("%d:%s", code, cause))
}

// h8 is cmd/qsdm's H8 for a canary producer (hl1PersistHook.h8 with Canary
// set and the strict family policy): the I7 audit of a local seal, then the
// ledger's OnDurableBlock and the guard's ObserveSeal. The persistence steps
// H1-H7 are not under test here.
func (w *rlfWorld) h8(blk *chain.Block) {
	local := w.localSeal.Load()
	if local {
		if v := legacymining.AuditTxFamilies(blk); len(v) > 0 {
			w.guard.Freeze(fmt.Sprintf("%s:height=%d tx=%s contract=%q", legacymining.CauseTxFamily, blk.Height, v[0].TxID, v[0].ContractID))
		}
	}
	if err := w.ledger.OnDurableBlock(blk, local); err != nil {
		w.mu.Lock()
		w.hookErrs = append(w.hookErrs, fmt.Sprintf("height %d: %v", blk.Height, err))
		w.mu.Unlock()
	}
	w.guard.ObserveSeal(blk.Height, local)
}

func newRLFWorld(t *testing.T) *rlfWorld {
	t.Helper()
	dir := t.TempDir()
	w := &rlfWorld{
		t: t, legacy: filepath.Join(dir, legacymining.LegacyDirName), clock: &rlfClock{},
		hash:        legacymining.ConfigHash(sha256.Sum256([]byte("ledger flood test: mining-public.json"))),
		claims:      map[legacymining.ProofID]rlfClaim{},
		xferPending: map[string]string{},
	}
	if err := os.Mkdir(w.legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	w.clock.ns.Store(time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC).UnixNano())

	w.accounts = chain.NewAccountStore()
	w.pool = mempool.New(mempool.DefaultConfig())
	w.bp = chain.NewBlockProducer(w.pool, w.accounts, chain.DefaultProducerConfig())
	w.receipts = chain.NewReceiptStore()
	w.bp.SetAppendReceiptStore(w.receipts)
	for i := 0; i < rlfXferFlood; i++ {
		s := fmt.Sprintf("rlf-payer-%03d", i)
		w.accounts.Credit(s, 1_000_000)
		w.senders = append(w.senders, s)
	}

	view := rlfEnrollments{nodes: map[string]legacymining.EnrollmentInfo{}}
	for i := 0; i < rlfOwners; i++ {
		owner, node := fmt.Sprintf("%064x", 0xa0+i), fmt.Sprintf("rlf-node-%d", i)
		w.owners, w.nodes = append(w.owners, owner), append(w.nodes, node)
		view.nodes[node] = legacymining.EnrollmentInfo{NodeID: node, Owner: owner, Active: true, FullyBonded: true, StakeDust: 10, RequiredDust: 10}
	}
	cfg := legacymining.Config{
		Version: legacymining.ConfigVersion2, MaxProofsPerMin: 600, MaxProofsPerMinPerOwner: 60,
		MaxProofsTotal: 1 << 40, MaxPending: 600, MaxPendingPerOwner: 50, OwnerEpochCapCell: 1 << 30,
		DifficultyBits: 16, RequireOperatorSig: true, RequireFullyBonded: true, BondedSlotCap: 4,
		BudgetCell: 1 << 40, ExpiresUnix: w.clock.Now().Add(24 * time.Hour).Unix(),
	}
	w.store = legacymining.NewSQLiteStoreV2()
	var err error
	w.guard, err = legacymining.NewGuard(legacymining.GuardOptions{
		Dir: w.legacy, Config: cfg, ConfigHash: w.hash, Release: "i8-ledger-flood-test", Store: w.store,
		FailStop: w.failStop, Mode: legacymining.ModePublic, Enrollments: view,
		OwnerAuth: func(*mining.Proof, string, string) error { return nil },
		Now:       w.clock.Now, Logf: func(string, ...any) {},
	})
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	w.ledger, err = legacymining.NewLedger(legacymining.LedgerConfig{Store: w.store, Guard: w.guard, Accounts: w.accounts})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	w.d, err = New(Config{
		Producer: w.bp, Pool: w.pool, Accounts: w.accounts, Logger: logging.NewSilentLogger(),
		FailStop: w.failStop, Ledger: w.ledger, Guard: w.guard, LocalSeal: &w.localSeal,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Genesis, sealed before the hook exists (as a restored chain would be).
	funder := chain.MiningRewardFunderAddress
	if err := w.pool.Add(&mempool.Tx{ID: "solo-heartbeat-genesis", Sender: funder, Recipient: funder, Nonce: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.bp.ProduceBlock(); err != nil {
		t.Fatalf("genesis: %v", err)
	}
	w.d.SyncFunderNonce()

	// S7-S14, then the hook, then S16.
	rep, err := legacymining.Reconcile(legacymining.ReconcileConfig{
		Store: w.store, DBPath: filepath.Join(w.legacy, legacymining.DBFile), Guard: w.guard, Ledger: w.ledger,
		Accounts: w.accounts, Blocks: w.bp.AllBlocks(), Release: "i8-ledger-flood-test", Now: w.clock.Now,
	})
	if err != nil || !rep.Clean || !rep.StoreOpen {
		t.Fatalf("reconcile: %+v, %v", rep, err)
	}
	t.Cleanup(func() { _ = w.store.Close() })
	w.bp.OnSealedBlock = w.h8
	w.guard.Activate(true)
	if st := w.guard.State(); st != legacymining.StateOpen {
		t.Fatalf("guard state %s after S16", st)
	}
	return w
}

// refill tops the pool up to rlfTokenFlood failing token txs (each from an
// unfunded sender, so it fails at apply) and gives every one of the
// rlfXferFlood funded senders a pending wallet transfer at its account nonce.
func (w *rlfWorld) refill(tokenFee, xferFee float64) {
	w.t.Helper()
	still := w.tokenPending[:0]
	for _, id := range w.tokenPending {
		if _, ok := w.pool.Get(id); ok {
			still = append(still, id)
		}
	}
	w.tokenPending = still
	for len(w.tokenPending) < rlfTokenFlood {
		w.tokens++
		id := fmt.Sprintf("rlf-token-%06d", w.tokens)
		tx := &mempool.Tx{ID: id, Sender: fmt.Sprintf("rlf-broke-%06d", w.tokens), Fee: tokenFee,
			ContractID: chain.QSDM20ContractID, Payload: []byte(`{"action":"mint"}`)}
		if err := w.pool.Add(tx); err != nil {
			w.t.Fatalf("add %s: %v", id, err)
		}
		w.tokenPending = append(w.tokenPending, id)
	}
	for _, s := range w.senders {
		if id, ok := w.xferPending[s]; ok {
			if _, pending := w.pool.Get(id); pending {
				continue
			}
		}
		acc, ok := w.accounts.Get(s)
		if !ok {
			w.t.Fatalf("sender %s missing", s)
		}
		id := fmt.Sprintf("rlf-xfer-%s-%d", s, acc.Nonce)
		tx := &mempool.Tx{ID: id, Sender: s, Recipient: "rlf-sink", Amount: 0.001, Fee: xferFee, Nonce: acc.Nonce,
			ContractID: chain.WalletTransferContractID}
		if err := w.pool.Add(tx); err != nil {
			w.t.Fatalf("add %s: %v", id, err)
		}
		w.xferPending[s] = id
	}
}

// accept is miningsvc's Submit steps 8-9 for a proof of owner i: commit the
// record, then enqueue it. due is the height the next tick seals.
func (w *rlfWorld) accept(i int, due uint64) {
	w.t.Helper()
	w.seq++
	var id legacymining.ProofID
	id[0] = 0x71
	binary.BigEndian.PutUint64(id[24:], w.seq)
	var nonce [32]byte
	nonce[0] = 0x4e
	binary.BigEndian.PutUint64(nonce[24:], w.seq)
	tip := w.bp.TipHeight()
	rec := legacymining.Record{ProofID: id, MinerAddr: w.owners[i], NodeID: w.nodes[i], AttNonce: nonce,
		WorkHeight: tip, AcceptTip: tip, AcceptedNS: w.clock.Now().UnixNano(), ConfigSHA256: w.hash,
		ProofJSON: []byte(fmt.Sprintf(`{"proof":%d}`, w.seq))}
	if err := w.store.Accept(rec); err != nil {
		w.t.Fatalf("accept: %v", err)
	}
	if err := w.ledger.Enqueue(rec); err != nil {
		w.t.Fatalf("enqueue: %v", err)
	}
	w.claims[id] = rlfClaim{owner: w.owners[i], due: due}
}

func (w *rlfWorld) markerExists(name string) bool {
	_, err := os.Lstat(filepath.Join(w.legacy, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatalf("stat %s: %v", name, err)
	}
	return err == nil
}

func (w *rlfWorld) trippedCause() string {
	data, err := os.ReadFile(filepath.Join(w.legacy, legacymining.TrippedCauseFile))
	if err != nil {
		return "(no " + legacymining.TrippedCauseFile + ")"
	}
	return strings.TrimSpace(string(data))
}

// The block driver pays every tick through a flood: the reward txs lead every
// block, every accepted proof is paid exactly once (on chain, in the ledger
// and in the store) in the block right after its acceptance, and the guard
// never latches FROZEN: no stall FREEZE (StallSeals) and no no-seal FREEZE
// (NoSealTimeout), no TRIPPED.json and no fail-stop. Two fee shapes: the
// transfers outbid the payouts (fee 0) and the failing token txs (the stall
// shape before i8), and the failing token txs outbid everything (the no-seal
// shape before i8).
func TestRealLedgerPaysEveryTickThroughAFlood(t *testing.T) {
	requireHLSQLite(t)
	if rlfTicks <= legacymining.StallSeals || time.Duration(rlfTicks)*DefaultPeriod <= legacymining.NoSealTimeout {
		t.Fatal("the run does not cross the FREEZE thresholds")
	}
	floor := chain.DustToCell(chain.QSDM20MinFeeDust)
	for _, tc := range []struct {
		name              string
		tokenFee, xferFee float64
	}{
		{"fee-paying transfers outbid the payouts", floor, 0.5},
		{"failing token txs outbid every other tx", 2.0, 0.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRLFWorld(t)
			var problems []string
			problem := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
			failedAttempts, appliedTransfers, sealed := 0, 0, 0
			for tick := 1; tick <= rlfTicks; tick++ {
				w.refill(tc.tokenFee, tc.xferFee)
				before := w.bp.TipHeight()
				for k := 0; k < rlfPerTick; k++ {
					w.accept((tick+2*k)%rlfOwners, before+1)
				}
				w.clock.Advance(DefaultPeriod)
				w.d.tick()

				if w.bp.TipHeight() != before+1 {
					problem("tick %d: no block sealed (tip %d)", tick, w.bp.TipHeight())
				} else {
					sealed++
					blk, _ := w.bp.LatestBlock()
					lead := 0
					for lead < len(blk.Transactions) && blk.Transactions[lead].ContractID == chain.MiningRewardContractID &&
						blk.Transactions[lead].Sender == chain.MiningRewardFunderAddress {
						lead++
					}
					if lead != rlfPerTick {
						first := "(empty)"
						if len(blk.Transactions) > 0 {
							first = blk.Transactions[0].ID
						}
						problem("tick %d: block %d is led by %d reward txs, want %d (first tx %s)", tick, blk.Height, lead, rlfPerTick, first)
					}
					// The load is checked per block: hundreds of failing token
					// txs tried and of fee-paying transfers applied after the
					// payouts, in every block.
					failedHere, appliedHere := 0, 0
					for _, tx := range blk.Transactions[lead:] {
						if tx.ContractID == chain.MiningRewardContractID {
							problem("tick %d: reward %s is not in the lead of block %d", tick, tx.ID, blk.Height)
						}
						if tx.ContractID == chain.WalletTransferContractID {
							appliedHere++
						}
					}
					for _, r := range w.receipts.GetByBlock(blk.Height) {
						if r.Status == chain.ReceiptFailed {
							failedHere++
						}
					}
					if failedHere < rlfMinPerBlock || appliedHere < rlfMinPerBlock {
						problem("tick %d: block %d has %d failed attempts and %d applied transfers, want at least %d of each",
							tick, blk.Height, failedHere, appliedHere, rlfMinPerBlock)
					}
					failedAttempts += failedHere
					appliedTransfers += appliedHere
				}
				if st := w.guard.State(); st != legacymining.StateOpen {
					problem("tick %d: guard %s (%s)", tick, st, w.trippedCause())
				}
				if n := w.ledger.Outstanding(); n != 0 {
					problem("tick %d: %d proofs still outstanding after the tick", tick, n)
				}
			}

			if len(problems) > 0 {
				shown := problems
				if len(shown) > 12 {
					shown = append(append([]string(nil), shown[:12]...), fmt.Sprintf("... and %d more", len(problems)-12))
				}
				t.Fatalf("%d of %d ticks sealed; guard %s; TRIPPED.json present %v (%s); fail-stops %q:\n  %s",
					sealed, rlfTicks, w.guard.State(), w.markerExists(legacymining.TrippedFile), w.trippedCause(),
					w.failStops, strings.Join(shown, "\n  "))
			}
			if len(w.failStops) != 0 || len(w.hookErrs) != 0 {
				t.Fatalf("fail-stops %q, H8 errors %q", w.failStops, w.hookErrs)
			}
			for _, m := range []string{legacymining.TrippedFile, legacymining.TrippedCauseFile, legacymining.AdmissionStoppedFile} {
				if w.markerExists(m) {
					t.Fatalf("%s exists: %s", m, w.trippedCause())
				}
			}
			if !w.markerExists(legacymining.TrippedArmedFile) {
				t.Fatalf("%s is not armed", legacymining.TrippedArmedFile)
			}

			// The flood was real: every block tried hundreds of failing token txs
			// and applied hundreds of fee-paying transfers after the payouts
			// (checked per block above; the totals are for the log).
			if failedAttempts < rlfTicks*rlfMinPerBlock || appliedTransfers < rlfTicks*rlfMinPerBlock {
				t.Fatalf("flood too small: %d failed attempts and %d applied transfers in %d blocks", failedAttempts, appliedTransfers, rlfTicks)
			}

			// Every accepted proof is paid exactly once, in the block after its
			// acceptance, to its owner, and the store records that payment.
			paidIn := map[legacymining.ProofID][]string{}
			paidAt := map[legacymining.ProofID]uint64{}
			for _, blk := range w.bp.AllBlocks() {
				for _, tx := range blk.Transactions {
					if tx.ContractID != chain.MiningRewardContractID {
						continue
					}
					ids, err := legacymining.DecodePayload(tx.Payload)
					if err != nil {
						t.Fatalf("block %d reward %s: %v", blk.Height, tx.ID, err)
					}
					for _, id := range ids {
						c, ok := w.claims[id]
						if !ok {
							t.Fatalf("block %d pays proof %x, which was never accepted", blk.Height, id[:8])
						}
						if tx.Recipient != c.owner {
							t.Fatalf("proof %x of %s paid to %s", id[:8], c.owner[:8], tx.Recipient[:8])
						}
						paidIn[id] = append(paidIn[id], tx.ID)
						paidAt[id] = blk.Height
					}
				}
			}
			ids := make([]legacymining.ProofID, 0, len(w.claims))
			for id, c := range w.claims {
				ids = append(ids, id)
				if len(paidIn[id]) != 1 {
					t.Fatalf("proof %x is paid %d times on chain", id[:8], len(paidIn[id]))
				}
				if paidAt[id] != c.due {
					t.Fatalf("proof %x due at %d was paid at %d", id[:8], c.due, paidAt[id])
				}
			}
			rows, err := w.store.Lookup(ids)
			if err != nil {
				t.Fatal(err)
			}
			for _, id := range ids {
				r, ok := rows[id]
				if !ok || r.PaidTxID != paidIn[id][0] || r.PaidHeight != paidAt[id] {
					t.Fatalf("store row of proof %x: %+v (ok %v), want paid by %s at %d", id[:8], r, ok, paidIn[id][0], paidAt[id])
				}
			}
			if got := w.ledger.Totals().Proofs; got != uint64(len(w.claims)) {
				t.Fatalf("ledger counts %d proofs, %d accepted", got, len(w.claims))
			}
			if s := w.d.Stats(); s.BlocksSealed != rlfTicks || s.BlocksFailed != 0 || s.ProofsPaid != uint64(len(w.claims)) || s.Halted {
				t.Fatalf("driver stats %+v, want %d sealed, 0 failed, %d proofs paid", s, rlfTicks, len(w.claims))
			}
			t.Logf("%d blocks: %d proofs paid once each, %d failed attempts, %d fee-paying transfers applied, pool %d after the run",
				rlfTicks, len(w.claims), failedAttempts, appliedTransfers, w.pool.Size())
		})
	}
}
