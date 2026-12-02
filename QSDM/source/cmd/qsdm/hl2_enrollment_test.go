package main

// reopened enrollment on the producer. The H8 audit and runtime
// key indexing, the admission rate limit, the switch-off wiring, a new
// zero-balance owner in public mode, and blocks with enrollment txs on every
// crash/replay path (S4, S4r, the tail replay) over a real state directory.

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

// signEnrollTx signs a qsdm/enroll/v2 envelope with w.
func (w *hl2Wallet) signEnrollTx(t *testing.T, id string, nonce uint64, payload []byte) *mempool.Tx {
	t.Helper()
	tx := &mempool.Tx{ID: id, Sender: w.owner, Nonce: nonce, Payload: payload, ContractID: enrollment.SignedContractID}
	env, err := enrollment.EnvelopeFromTransaction(tx)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := env.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(w.priv, canonical, nil, true, sig); err != nil {
		t.Fatal(err)
	}
	tx.PublicKey, tx.Signature = hex.EncodeToString(w.pub), hex.EncodeToString(sig)
	return tx
}

// hl2gDeferred is a zero-stake deferred-bond enroll payload whose Hashcash
// nonce is precomputed (hl1rDeferredEnrollNonceA/B; the digest binds the
// payload only).
func hl2gDeferred(t *testing.T, b bool) []byte {
	t.Helper()
	node, gpu, work := "hl1r-deferred-node", "GPU-hl1r-0000-deferred", uint64(hl1rDeferredEnrollNonceA)
	if b {
		node, gpu, work = "hl1r-deferred-node-b", "GPU-hl1r-0000-deferred-b", hl1rDeferredEnrollNonceB
	}
	raw, err := enrollment.EncodeEnrollPayload(enrollment.EnrollPayload{NodeID: node, GPUUUID: gpu,
		HMACKey: bytes.Repeat([]byte{0xAB}, 32), BondMode: enrollment.BondModeMiningRewards, WorkNonce: work})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func hl2gUnenroll(t *testing.T, node string) []byte {
	t.Helper()
	raw, err := enrollment.EncodeUnenrollPayload(enrollment.UnenrollPayload{NodeID: node, Reason: "retiring"})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// -----------------------------------------------------------------------------
// H8
// -----------------------------------------------------------------------------

func TestHL2EnrollmentHookFamilyAudit(t *testing.T) {
	enroll := &mempool.Tx{ID: "e2", Sender: "a", ContractID: enrollment.SignedContractID}
	unenroll := &mempool.Tx{ID: "u2", Sender: "a", ContractID: enrollment.SignedContractID}
	v1 := &mempool.Tx{ID: "e1", Sender: "a", ContractID: enrollment.ContractID}
	for _, tc := range []struct {
		name   string
		open   bool
		local  bool
		txs    []*mempool.Tx
		count  uint64
		freeze bool
		after  int
	}{
		{"switch off: v2 enrollment freezes (HL1)", false, true, []*mempool.Tx{hl1Heartbeat(1), enroll, unenroll}, 2, true, 0},
		{"switch on: v2 enroll and unenroll are clean", true, true, []*mempool.Tx{hl1Heartbeat(1), enroll, unenroll}, 0, false, 1},
		{"switch on: v1 enrollment still freezes", true, true, []*mempool.Tx{hl1Heartbeat(1), enroll, v1}, 1, true, 1},
		{"switch on: non-local block is not audited", true, false, []*mempool.Tx{enroll}, 0, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &hl1Recorder{}
			h, guard := hl1TestHook(rec, &hl1FailStopRecord{}, &hl1DurableTip{}, true)
			after := 0
			if tc.open {
				h.Families = legacymining.TxFamilyPolicy{Enrollment: true}
				h.AfterAudit = func(*chain.Block) { after++ }
			}
			h.LocalSeal.Store(tc.local)
			h.OnSealedBlock(hl1TestBlock(5, tc.txs...))
			if got := h.Metrics.unexpected.Load(); got != tc.count {
				t.Fatalf("hl1_unexpected_tx_family_total = %d, want %d", got, tc.count)
			}
			fz := guard.Freezes()
			if tc.freeze != (len(fz) == 1) || (tc.freeze && !strings.HasPrefix(fz[0], legacymining.CauseTxFamily+":")) {
				t.Fatalf("freezes = %q, want freeze=%v", fz, tc.freeze)
			}
			if after != tc.after {
				t.Fatalf("AfterAudit ran %d times, want %d", after, tc.after)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// Admission rate limit and switch
// -----------------------------------------------------------------------------

type hl2gInner struct {
	err   error
	added []string
}

func (s *hl2gInner) Add(tx *mempool.Tx) error {
	if s.err != nil {
		return s.err
	}
	s.added = append(s.added, tx.ID)
	return nil
}

// rc1112 (the owner's choice "separate lane"): enrollments that lock the bond up
// front have their own lane, so a flood of free deferred-bond enrollments can
// never block them; unenrolls stay in the shared lane; a refused bonded
// enrollment does not use up a token of its lane.
func TestHL2EnrollmentBondedLane(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	inner := &hl2gInner{}
	s := newHL2EnrollmentSubmitter(inner, 1, func() time.Time { return now })
	s.stats = &hl2EnrollmentStats{}
	w := newHL2Wallet(t)
	bonded := func(node string) []byte {
		t.Helper()
		raw, err := enrollment.EncodeEnrollPayload(enrollment.EnrollPayload{NodeID: node, GPUUUID: "GPU-" + node,
			HMACKey: bytes.Repeat([]byte{0xCD}, 32), StakeDust: mining.MinEnrollStakeDust, BondMode: enrollment.BondModeUpfront})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if err := s.Add(w.signEnrollTx(t, "free-1", 0, hl2gDeferred(t, false))); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(w.signEnrollTx(t, "free-2", 0, hl2gDeferred(t, true))); !errors.Is(err, mempool.ErrMempoolFull) {
		t.Fatalf("second free enrollment in the shared lane: %v, want ErrMempoolFull", err)
	}
	if err := s.Add(w.signEnrollTx(t, "unenroll", 0, hl2gUnenroll(t, "n"))); !errors.Is(err, mempool.ErrMempoolFull) {
		t.Fatalf("an unenroll stays in the shared lane: %v, want ErrMempoolFull", err)
	}
	inner.err = errors.New("chain: enrollment admission refused: insufficient balance")
	if err := s.Add(w.signEnrollTx(t, "bonded-poor", 0, bonded("node-poor"))); err == nil {
		t.Fatal("inner refusal not returned")
	}
	inner.err = nil
	if err := s.Add(w.signEnrollTx(t, "bonded-1", 0, bonded("node-b1"))); err != nil {
		t.Fatalf("a bonded enrollment while the shared lane is full: %v", err)
	}
	if err := s.Add(w.signEnrollTx(t, "bonded-2", 0, bonded("node-b2"))); !errors.Is(err, mempool.ErrMempoolFull) {
		t.Fatalf("the bonded lane has its own limit: %v, want ErrMempoolFull", err)
	}
	if got := strings.Join(inner.added, ","); got != "free-1,bonded-1" {
		t.Fatalf("added %s", got)
	}
}

func TestHL2EnrollmentSubmitterRateLimit(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	inner := &hl2gInner{}
	s := newHL2EnrollmentSubmitter(inner, 2, func() time.Time { return now })
	stats := &hl2EnrollmentStats{}
	s.stats = stats
	w := newHL2Wallet(t)
	enroll := func(id string) *mempool.Tx { return w.signEnrollTx(t, id, 0, hl2gDeferred(t, false)) }
	if err := s.Add(enroll("a")); err != nil {
		t.Fatal(err)
	}
	// A refused tx does not use up a token.
	inner.err = errors.New("chain: enrollment admission refused: nonce mismatch")
	if err := s.Add(enroll("bad")); err == nil {
		t.Fatal("inner refusal not returned")
	}
	inner.err = nil
	if err := s.Add(w.signEnrollTx(t, "u", 0, hl2gUnenroll(t, "n"))); err != nil {
		t.Fatal(err)
	}
	err := s.Add(enroll("c"))
	if !errors.Is(err, mempool.ErrMempoolFull) {
		t.Fatalf("over the rate: %v, want ErrMempoolFull (503)", err)
	}
	now = now.Add(30 * time.Second) // one token per 30 s at 2/min
	if err := s.Add(enroll("d")); err != nil {
		t.Fatalf("after refill: %v", err)
	}
	if err := s.Add(enroll("e")); !errors.Is(err, mempool.ErrMempoolFull) {
		t.Fatalf("second after refill: %v", err)
	}
	if got := strings.Join(inner.added, ","); got != "a,u,d" {
		t.Fatalf("added %s", got)
	}
	if stats.admission[0][0].Load() != 2 || stats.admission[1][0].Load() != 1 || stats.admission[0][1].Load() != 2 || stats.admission[0][2].Load() != 1 {
		t.Fatalf("stats %v", &stats.admission)
	}
}

func TestHL2EnrollmentRateEnv(t *testing.T) {
	for v, want := range map[string]int{"": 30, " 45 ": 45, "1": 1, "600": 600, "0": -1, "601": -1, "x": -1, "-3": -1} {
		got, err := hl2EnrollmentRate(func(string) string { return v })
		if (want < 0) != (err != nil) || (want > 0 && got != want) {
			t.Errorf("%q: %d, %v; want %d", v, got, err, want)
		}
	}
}

// With the switch off main() installs nothing of the enrollment-open path:
// the submitter, its metrics, the rate env and the H8 after-audit step are
// only inside an `if hl2EnrollOpen` block. The I7 enrollment policy follows
// the wired signed enrollment routes (v2Wired.EnrollmentState), as it does on
// a node without the switch, and reaches the Ledger and the H8 hook.
func TestHL2EnrollmentSwitchOffWiring(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	guarded := []string{"hl2InstallEnrollmentSubmitter", "hl2EnrollmentMetricsCollector", "hl2EnrollmentRate", "hl1Hook.AfterAudit", "hl2Enroll.storeOpen"}
	inside := map[string]int{}
	ast.Inspect(f, func(n ast.Node) bool {
		ifs, ok := n.(*ast.IfStmt)
		if !ok {
			return true
		}
		if id, ok := ifs.Cond.(*ast.Ident); !ok || id.Name != "hl2EnrollOpen" {
			return true
		}
		body := string(src[fset.Position(ifs.Body.Lbrace).Offset:fset.Position(ifs.Body.Rbrace).Offset])
		for _, g := range guarded {
			inside[g] += strings.Count(body, g)
		}
		return true
	})
	for _, g := range guarded {
		if total := strings.Count(string(src), g); total == 0 || inside[g] != total {
			t.Errorf("%s: %d uses, %d inside `if hl2EnrollOpen`", g, total, inside[g])
		}
	}
	if !strings.Contains(string(src), "hl1Boot.Families = legacymining.TxFamilyPolicy{Enrollment: v2Wired.EnrollmentState != nil}") {
		t.Error("the Ledger policy does not follow the wired enrollment routes")
	}
	if !strings.Contains(string(src), "hl1Hook.Families = hl1Boot.Families") {
		t.Error("the H8 hook does not get the Ledger's policy")
	}
	if !strings.Contains(string(src), "Families: boot.Families})") {
		t.Error("hl1NewCanary does not pass the policy to the Ledger")
	}
}

// -----------------------------------------------------------------------------
// A new zero-balance owner in public mode
// -----------------------------------------------------------------------------

// A deferred-bond owner enrolled at runtime (signed v2 tx through the
// consensus applier, zero balance, account created) is refused until its
// enrollment exists and its operator key is indexed at H8; it then mines at
// deferred_slot_weight_permille per node through the per-owner bucket, a
// config with require_fully_bonded refuses it, and its unenroll closes it.
func TestHL2EnrollmentNewOwnerInPublicMode(t *testing.T) {
	existing, fresh := newHL2Wallet(t), newHL2Wallet(t)
	st := enrollment.NewInMemoryState()
	hl2Enroll(t, st, "node-x", existing.owner, "GPU-x", mining.MinEnrollStakeDust)
	accounts := chain.NewAccountStore()
	accounts.Credit(chain.MiningRewardFunderAddress, 1000)
	cfg := legacymining.Config{
		Version: 2, MaxProofsPerMin: 60, MaxProofsPerMinPerOwner: 10, MaxProofsTotal: 1000, MaxPending: 100,
		MaxPendingPerOwner: 10, OwnerEpochCapCell: 100, DifficultyBits: 24, RequireOperatorSig: true,
		RequireFullyBonded: false, DeferredSlotWeightPermille: 100, BondedSlotCap: 1, BudgetCell: 1000,
		ExpiresUnix: time.Now().Add(time.Hour).Unix(),
	}
	env := legacymining.Env{Mode: legacymining.ModePublic, DBPath: hl2LegacyDir(t) + "/" + legacymining.DBFile}
	parts := hl1NewCanary(hl1BootConfig{Env: env, Config: cfg, Families: legacymining.TxFamilyPolicy{Enrollment: true}}, true, accounts, st)
	if !parts.enabled() {
		t.Fatalf("parts: %s", parts.status())
	}
	hl2HydrateOperatorKeys(parts, []*chain.Block{{Height: 1, Transactions: []*mempool.Tx{
		{ID: "ex", Sender: existing.owner, ContractID: enrollment.SignedContractID, PublicKey: hex.EncodeToString(existing.pub)}}}}, false)
	g := parts.guard
	node, gpu := "hl1r-deferred-node", "GPU-hl1r-0000-deferred"
	proof := func() []byte { return hl2Proof(t, fresh, fresh.owner, node, gpu) }
	if _, err := g.Precheck(proof()); legacymining.RejectKindOf(err) != legacymining.KindNotEnrolled {
		t.Fatalf("before enrollment: %v", err)
	}

	applier := chain.NewEnrollmentApplier(accounts, st)
	tx := fresh.signEnrollTx(t, "enroll-fresh", 0, hl2gDeferred(t, false))
	if err := applier.ApplyEnrollmentTx(tx, 5); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if acc, ok := accounts.Get(fresh.owner); !ok || acc.Balance != 0 || acc.Nonce != 1 {
		t.Fatalf("account %+v %v", acc, ok)
	}
	// Enrolled (live state) but not yet durable: the key is not indexed, so
	// require_operator_sig refuses it.
	if _, err := g.Precheck(proof()); legacymining.RejectKindOf(err) != legacymining.KindBadOperatorSig {
		t.Fatalf("before H8: %v", err)
	}
	stats := &hl2EnrollmentStats{}
	rt := &hl2EnrollmentRuntime{parts: parts, stats: stats}
	rt.afterH8(&chain.Block{Height: 5, Transactions: []*mempool.Tx{hl1Heartbeat(4), tx}})
	if stats.keysAdded.Load() != 1 || stats.sealed[0].Load() != 1 {
		t.Fatalf("H8 stats: keys %d sealed %d", stats.keysAdded.Load(), stats.sealed[0].Load())
	}
	c, err := g.Precheck(proof())
	if err != nil || c.Owner != fresh.owner {
		t.Fatalf("after H8: %+v, %v", c, err)
	}
	if r := g.OwnerRate(fresh.owner); r != 1 {
		t.Fatalf("OwnerRate = %v, want 10 x 100/1000", r)
	}
	// The bucket holds max(rate, 1) = 1 token: the zero-balance owner gets
	// exactly its deferred weight.
	if err := g.TakeOwnerRate(c); err != nil {
		t.Fatalf("first take: %v", err)
	}
	if err := g.TakeOwnerRate(c); legacymining.RejectKindOf(err) != legacymining.KindOwnerRateLimited {
		t.Fatalf("second take: %v", err)
	}
	// A second deferred node adds another 1/10 slot, nothing more.
	tx2 := fresh.signEnrollTx(t, "enroll-fresh-b", 1, hl2gDeferred(t, true))
	if err := applier.ApplyEnrollmentTx(tx2, 6); err != nil {
		t.Fatalf("apply b: %v", err)
	}
	if r := g.OwnerRate(fresh.owner); r != 2 {
		t.Fatalf("OwnerRate with two deferred nodes = %v, want 2", r)
	}
	// require_fully_bonded refuses the new owner.
	strict := cfg
	strict.RequireFullyBonded, strict.DeferredSlotWeightPermille = true, 0
	env2 := legacymining.Env{Mode: legacymining.ModePublic, DBPath: hl2LegacyDir(t) + "/" + legacymining.DBFile}
	parts2 := hl1NewCanary(hl1BootConfig{Env: env2, Config: strict}, true, accounts, st)
	hl2HydrateOperatorKeys(parts2, []*chain.Block{{Height: 5, Transactions: []*mempool.Tx{tx}}}, false)
	if _, err := parts2.guard.Precheck(proof()); legacymining.RejectKindOf(err) != legacymining.KindNotEnrolled {
		t.Fatalf("require_fully_bonded: %v", err)
	}
	// Unenroll closes the node at once.
	un := fresh.signEnrollTx(t, "unenroll-fresh", 2, hl2gUnenroll(t, node))
	if err := applier.ApplyEnrollmentTx(un, 7); err != nil {
		t.Fatalf("unenroll: %v", err)
	}
	if _, err := g.Precheck(proof()); legacymining.RejectKindOf(err) != legacymining.KindNotEnrolled {
		t.Fatalf("after unenroll: %v", err)
	}
	// A block without an enrollment tx indexes nothing.
	before := stats.keysAdded.Load()
	other := newHL2Wallet(t)
	rt.afterH8(&chain.Block{Height: 8, Transactions: []*mempool.Tx{{ID: "wt", Sender: other.owner, ContractID: chain.WalletTransferContractID, PublicKey: hex.EncodeToString(other.pub)}}})
	if stats.keysAdded.Load() != before {
		t.Fatal("a block without enrollment txs indexed a key")
	}
}

// -----------------------------------------------------------------------------
// Crash and replay with enrollment txs in the tip block
// -----------------------------------------------------------------------------

// hl2gPlan: a fresh zero-balance wallet enrolls a deferred-bond node in
// block n (the tip that crashes).
func hl2gPlan(t *testing.T, w *hl2Wallet, n uint64) hl1rPlan {
	return func(h uint64, sender string, nonce uint64) []*mempool.Tx {
		if sender != hl1rSenders[0] || h != n {
			return nil
		}
		return []*mempool.Tx{hl1rSelfTransfer(sender, nonce), w.signEnrollTx(t, "hl2g-enroll", 0, hl2gDeferred(t, false))}
	}
}

func hl2gHasRecord(t *testing.T, st *hl1ReplayStack, owner string) {
	t.Helper()
	rec, err := st.v2.EnrollmentState.Lookup("hl1r-deferred-node")
	if err != nil || rec == nil || rec.Owner != owner || !rec.Active() {
		t.Fatalf("recovered enrollment record = %+v, %v", rec, err)
	}
}

// The recovered enrollment state equals the crashed core's live state
// (which applied N), canonically.
func hl2gSameEnrollment(t *testing.T, st *hl1ReplayStack, f *hl1rFixture) {
	t.Helper()
	eq, err := hl1EnrollmentEqual(st.v2.EnrollmentState, f.core.st.v2.EnrollmentState)
	if err != nil || !eq {
		t.Fatalf("recovered enrollment state differs from the live state that sealed N (err %v)", err)
	}
}

func hl2gWithRootActivation(t *testing.T, h uint64) {
	t.Helper()
	prev := chain.EnrollmentStateRootActivationHeight()
	chain.SetEnrollmentStateRootActivationHeight(h)
	t.Cleanup(func() { chain.SetEnrollmentStateRootActivationHeight(prev) })
}

// C6a (H5 wrote nothing): S4r replays N with its enroll tx onto .h<N-1>,
// the replayed enrollment state equals the restored one, N's receipts are
// completed and W := N; with and without the transition, and with the
// enrollment state root under the transition. (Without the transition, the
// restore path, like main(), checks the root before it loads the enrollment
// snapshot, so an active enrollment root with any enrollment record never
// boots there; that limitation from before reopened enrollment is not exercised. The producer runs
// under the transition.)
func TestHL2EnrollmentTipBlockS4r(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const n = 5
	for _, root := range []bool{false, true} {
		for _, transition := range []bool{false, true} {
			if root && !transition {
				continue
			}
			t.Run(fmt.Sprintf("root=%v transition=%v", root, transition), func(t *testing.T) {
				if root {
					hl2gWithRootActivation(t, 1)
				} else {
					hl2gWithRootActivation(t, 0)
				}
				w := newHL2Wallet(t)
				f := hl1rCrashPlan(t, transition, n, "H5", hl2gPlan(t, w, n))
				if !hl2poeHasTx(f.blkJ, "hl2g-enroll") {
					t.Fatal("the enroll tx is not in the tip block")
				}
				st, s4r, s5, err := hl1rBootWith(t, f.dir, f.policy, hl1OSFS{}, nil)
				if err != nil || !s4r.Gate || len(s4r.Regenerated) != len(f.blkJ.Transactions) || !s5.Wrote || s5.DurableTip != n {
					t.Fatalf("boot: %+v %+v %v", s4r, s5, err)
				}
				hl1rCheckReceiptsAtN(t, f, st)
				hl2gHasRecord(t, st, w.owner)
				hl2gSameEnrollment(t, st, f)
			})
		}
	}
}

// C5 (killed after H3: accounts at N, enrollment snapshot at N-1) with an
// enroll tx in N: the boot refuses (the S4 root check when the root covers
// enrollment, else S4r's enrollment comparison, R-C6 -> R-C4) with W at
// N-1; the R-C4 tail replay recovers N from .h<N-1>, the next boot passes
// with the new enrollment equal to the live state, the chain continues, and
// the new owner's unenroll seals in N+1. C4 (killed after H2) is replayed
// the same way. The enrollment root runs under the transition only (see
// TestHL2EnrollmentTipBlockS4r).
func TestHL2EnrollmentTipBlockC5AndC4Replay(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const n = 5
	for _, tc := range []struct {
		fault      string
		root       bool
		transition bool
	}{
		{"H4", false, false}, {"H4", false, true}, {"H4", true, true},
		{"H3", false, false}, {"H3", true, true},
	} {
		t.Run(fmt.Sprintf("%s root=%v transition=%v", map[string]string{"H4": "C5", "H3": "C4"}[tc.fault], tc.root, tc.transition), func(t *testing.T) {
			if tc.root {
				hl2gWithRootActivation(t, 1)
			} else {
				hl2gWithRootActivation(t, 0)
			}
			w := newHL2Wallet(t)
			f := hl1rCrashPlan(t, tc.transition, n, tc.fault, hl2gPlan(t, w, n))
			_, _, _, err := hl1rBootWith(t, f.dir, f.policy, hl1OSFS{}, nil)
			if err == nil {
				t.Fatal("the crash state booted although the enrollment snapshot is behind N")
			}
			if tc.fault == "H4" && !tc.root && !strings.Contains(err.Error(), hl1S4rRouteC6C4) {
				t.Fatalf("C5 without the enrollment root: %v, want the S4r R-C4 route", err)
			}
			if w := hl1rW(t, f.dir); w.Height != n-1 {
				t.Fatalf("W after the refusal = %+v", w)
			}
			res, err, ex := hl1rReplay(t, f.dir, f.policy)
			if err != nil || ex.code != -1 || res.J.Height != n || res.J.Hash != f.blkJ.Hash {
				t.Fatalf("replay: %v (exit %d)", err, ex.code)
			}
			st, s5, err := hl1rBoot(t, f.dir, f.policy)
			if err != nil || !s5.DurableTipSet || s5.DurableTip != n {
				t.Fatalf("boot after replay: %+v, %v", s5, err)
			}
			hl2gHasRecord(t, st, w.owner)
			hl2gSameEnrollment(t, st, f)

			// The chain continues; the new owner unenrolls in N+1.
			c := hl1rStartCore(t, f.dir, f.policy, f.signer)
			c.plan = func(h uint64, sender string, nonce uint64) []*mempool.Tx {
				if sender != hl1rSenders[0] {
					return nil
				}
				return []*mempool.Tx{hl1rSelfTransfer(sender, nonce), w.signEnrollTx(t, "hl2g-unenroll", 1, hl2gUnenroll(t, "hl1r-deferred-node"))}
			}
			next := c.seal()
			if next.Height != n+1 || !hl2poeHasTx(next, "hl2g-unenroll") {
				t.Fatalf("next seal %d without the unenroll", next.Height)
			}
			if rec, _ := c.st.v2.EnrollmentState.Lookup("hl1r-deferred-node"); rec == nil || rec.Active() {
				t.Fatalf("after the unenroll: %+v", rec)
			}
		})
	}
}
