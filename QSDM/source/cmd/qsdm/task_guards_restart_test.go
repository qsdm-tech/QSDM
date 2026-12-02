package main

// The rc1120 rules: the task and recovery-capsule replay guards in
// the block state root, through the restore paths. Restarts across the rc1120
// rules height (main's restore and reconcilePersistedStateTail, with and
// without a producer transition), S4r and the tail replay at and above it,
// the boot replay's skip counters, a node whose guards differ,
// findPersistedSnapshotBlock, and the main tip check.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
	"github.com/blackbeardONE/QSDM/pkg/walletrecovery"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

func setGuardRulesHeight(t *testing.T, h uint64) {
	t.Helper()
	chain.SetRC1120RulesHeight(h)
	t.Cleanup(func() { chain.SetRC1120RulesHeight(0) })
}

// guardWallet is an ML-DSA-87 wallet: it signs task actions and registers
// recovery capsules.
type guardWallet struct {
	pub, privRaw []byte
	priv         *mldsa87.PrivateKey
	address      string
}

func newGuardWallet(t *testing.T) *guardWallet {
	t.Helper()
	pk, sk, err := mldsa87.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := pk.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	privRaw, err := sk.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	return &guardWallet{pub: pub, privRaw: privRaw, priv: sk, address: hex.EncodeToString(sum[:])}
}

func (w *guardWallet) sign(t *testing.T, msg []byte) string {
	t.Helper()
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(w.priv, msg, nil, true, sig); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(sig)
}

func (w *guardWallet) taskTx(t *testing.T, a chain.TaskAction) *mempool.Tx {
	t.Helper()
	a.Sender = w.address
	msg, err := chain.CanonicalTaskActionSigningBytes(a)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	return &mempool.Tx{ID: a.ID, Sender: a.Sender, Nonce: a.Nonce, Payload: payload, ContractID: chain.TaskContractID,
		Signature: w.sign(t, msg), PublicKey: hex.EncodeToString(w.pub)}
}

func (w *guardWallet) recoveryTx(t *testing.T, id string, nonce uint64) *mempool.Tx {
	t.Helper()
	material, err := walletrecovery.GenerateLegacyCapsule(w.address, w.pub, w.privRaw)
	if err != nil {
		t.Fatal(err)
	}
	defer material.ZeroSecrets()
	payload, err := json.Marshal(chain.RecoveryCapsuleAction{ID: id, Sender: w.address, Action: chain.RecoveryCapsuleActionRegister,
		Locator: material.Capsule.Locator, Capsule: material.Capsule, Nonce: nonce,
		Timestamp: time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano)})
	if err != nil {
		t.Fatal(err)
	}
	return &mempool.Tx{ID: id, Sender: w.address, Nonce: nonce, Payload: payload, ContractID: chain.RecoveryCapsuleContractID,
		Signature: w.sign(t, payload), PublicKey: hex.EncodeToString(w.pub)}
}

// guardPlan is the tx plan (hl1rPlan) of the restart tests. Sender a funds a
// task wallet and a recovery wallet in the first block it plans; after that
// each block carries one signed task action by the task wallet (a stake, then
// start and stop in turn) and, two blocks before the rc1120 height and one
// after it, a recovery-capsule registration. Below the height sender a also
// sends its self-transfer and sender b its default one; from the height plain
// transfers are refused (R0), so neither sends one.
type guardPlan struct {
	h                   uint64
	task, rec           *guardWallet
	funded              bool
	taskNonce, recNonce uint64
	actions             int
}

func newGuardPlan(t *testing.T, h uint64) *guardPlan {
	return &guardPlan{h: h, task: newGuardWallet(t), rec: newGuardWallet(t)}
}

func (p *guardPlan) plan(t *testing.T) hl1rPlan {
	return func(h uint64, sender string, nonce uint64) []*mempool.Tx {
		active := chain.RC1120RulesActiveAt(h)
		if sender != hl1rSenders[0] {
			if active {
				return []*mempool.Tx{}
			}
			return nil
		}
		if h == 0 {
			return nil
		}
		if !p.funded {
			p.funded = true
			return []*mempool.Tx{
				{ID: fmt.Sprintf("guard-fund-task-%d", h), Sender: sender, Recipient: p.task.address, Amount: 50, Nonce: nonce},
				{ID: fmt.Sprintf("guard-fund-rec-%d", h), Sender: sender, Recipient: p.rec.address, Amount: 1, Nonce: nonce + 1},
			}
		}
		var txs []*mempool.Tx
		if !active {
			txs = append(txs, hl1rSelfTransfer(sender, nonce))
		}
		action, amount := "stake", 5.0
		if p.actions > 0 {
			action, amount = "start", 0
			if p.actions%2 == 0 {
				action = "stop"
			}
		}
		txs = append(txs, p.task.taskTx(t, chain.TaskAction{ID: fmt.Sprintf("guard-task-%d", h), TaskID: "guard-task",
			Action: action, Amount: amount, Nonce: p.taskNonce, Timestamp: "2026-11-23T00:00:00Z"}))
		p.taskNonce++
		p.actions++
		if h+2 == p.h || h == p.h+1 {
			txs = append(txs, p.rec.recoveryTx(t, fmt.Sprintf("guard-recovery-%d", h), p.recNonce))
			p.recNonce++
		}
		return txs
	}
}

// guardSealed counts the task actions and recovery registrations sealed at
// or above the rc1120 height, and fails if a block there holds no task action
// (the plan puts one in each: a dropped one would leave the test vacuous).
func guardSealed(t *testing.T, st *hl1ReplayStack, from uint64) (tasks, recoveries int) {
	t.Helper()
	tip := st.producer.TipHeight()
	for h := from; h <= tip; h++ {
		blk, ok := st.producer.GetBlock(h)
		if !ok {
			t.Fatalf("block %d missing", h)
		}
		before := tasks
		for _, tx := range blk.Transactions {
			switch tx.ContractID {
			case chain.TaskContractID:
				tasks++
			case chain.RecoveryCapsuleContractID:
				recoveries++
			}
		}
		if tasks == before {
			t.Fatalf("block %d holds no task action", h)
		}
	}
	return tasks, recoveries
}

// guardRoots are a node's guard commitments: the log at or above the height,
// the maps below it (GuardBase never begins a log).
func guardRoots(st *hl1ReplayStack, tip uint64) string {
	if chain.RC1120RulesActiveAt(tip) {
		return st.v2.TaskState.GuardRoot() + "/" + st.v2.RecoveryState.GuardRoot()
	}
	return st.v2.TaskState.GuardBase() + "/" + st.v2.RecoveryState.GuardBase()
}

// A producer (the replay stack, main's wiring) seals task actions and
// recovery-capsule registrations across the rc1120 height and restarts below
// it, at it and above it. Every boot (main's restore, and without a transition
// reconcilePersistedStateTail too) rebuilds the guards from the journal and
// reproduces the tip's root, which commits them from the height; the rebuilt
// guards equal the crashed node's.
func TestTaskGuardsRestartAcrossTheRC1120Height(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const h = 6
	for _, transition := range []bool{false, true} {
		t.Run(fmt.Sprintf("transition=%v", transition), func(t *testing.T) {
			setGuardRulesHeight(t, h)
			dir := t.TempDir()
			var policy *producerpolicy.Transition
			var signer chain.BFTSigner = hl1rSigner(t)
			if transition {
				p, repl := hl1rTransitionPrefix(t, dir, 2)
				policy, signer = p, repl
			}
			plan := newGuardPlan(t, h)
			c := hl1rStartCore(t, dir, policy, signer)
			c.plan = plan.plan(t)
			for _, stop := range []uint64{h - 1, h, h + 2} {
				for !c.st.producer.HasTip() || c.st.producer.TipHeight() < stop {
					c.seal()
				}
				before := guardRoots(c.st, stop)
				tasksBefore := c.st.v2.TaskState.Count()
				c.crash()
				c = hl1rStartCore(t, dir, policy, signer) // the boot, which must accept the state
				c.plan = plan.plan(t)
				if tip := c.st.producer.TipHeight(); tip != stop {
					t.Fatalf("booted tip %d, want %d", tip, stop)
				}
				if after := guardRoots(c.st, stop); after != before || c.st.v2.TaskState.Count() != tasksBefore {
					t.Fatalf("tip %d: guards %s after the boot, %s before", stop, after, before)
				}
			}
			if tasks, recoveries := guardSealed(t, c.st, h); tasks != 3 || recoveries != 1 {
				t.Fatalf("sealed from the height: %d task actions, %d registrations; want 3 and 1", tasks, recoveries)
			}
			if plan.recNonce != 2 {
				t.Fatalf("the plan sealed %d registrations, want 2", plan.recNonce)
			}
		})
	}
}

// S4r (a crash after the journal, before the receipts) replays block N >= the
// height onto the N-1 pair, and the tail replay (a crash before the accounts)
// re-applies it: both through the guard roots.
func TestTaskGuardsS4rAndTailReplayAboveTheRC1120Height(t *testing.T) {
	if testing.Short() {
		t.Skip("state-directory recovery test")
	}
	const h, n = 4, 6
	for _, transition := range []bool{false, true} {
		t.Run(fmt.Sprintf("transition=%v", transition), func(t *testing.T) {
			setGuardRulesHeight(t, h)
			f := hl1rCrashPlan(t, transition, n, "H5", newGuardPlan(t, h).plan(t))
			if tasks, recoveries := guardSealed(t, f.core.st, h); tasks != n-h+1 || recoveries != 1 {
				t.Fatalf("sealed from the height: %d task actions, %d registrations", tasks, recoveries)
			}
			st, s4r, s5, err := hl1rBootWith(t, f.dir, f.policy, hl1OSFS{}, nil)
			if err != nil || !s4r.Gate || s4r.Height != n || len(s4r.Regenerated) != len(f.blkJ.Transactions) || !s5.Wrote || s5.DurableTip != n {
				t.Fatalf("boot (S4r): err=%v S4r=%+v S5=%+v", err, s4r, s5)
			}
			hl1rCheckReceiptsAtN(t, f, st)
			g := hl1rCrashPlan(t, transition, n, "H3", newGuardPlan(t, h).plan(t))
			res, err, ex := hl1rReplay(t, g.dir, g.policy)
			if err != nil || ex.code != -1 || res.J.Height != n || res.J.Hash != g.blkJ.Hash {
				t.Fatalf("tail replay: err=%v exit=%d J=%d", err, ex.code, res.J.Height)
			}
		})
	}
}

// The boot replay counts the committed task actions it skips, and those at or
// above the rc1120 height apart (with the first one's height); with the height
// unset or above the blocks there are none of those.
func TestTaskReplaySkipsAreCountedFromTheRC1120Height(t *testing.T) {
	act := func(id, action string, amount float64, nonce uint64) *mempool.Tx {
		return taskReplayTx(t, chain.TaskAction{ID: id, Sender: "alice", TaskID: "task-1", Action: action, Amount: amount,
			Nonce: nonce, Timestamp: "2026-11-23T00:00:00Z"})
	}
	blocks := []*chain.Block{
		{Height: 1, Transactions: []*mempool.Tx{act("start-before-stake", "start", 0, 1)}}, // requires stake (history holds these)
		{Height: 2, Transactions: []*mempool.Tx{act("stake", "stake", 2, 2)}},
		{Height: 3, Transactions: []*mempool.Tx{act("stake", "stake", 2, 3)}},       // a repeated action ID
		{Height: 4, Transactions: []*mempool.Tx{act("stake-again", "stake", 1, 2)}}, // a used nonce
	}
	for _, c := range []struct {
		rules uint64
		want  taskReplaySkips
	}{
		{0, taskReplaySkips{Total: 3}},
		{3, taskReplaySkips{Total: 3, FromRC1120: 2, FirstAt: 3}},
		{4, taskReplaySkips{Total: 3, FromRC1120: 1, FirstAt: 4}},
		{1_320_000, taskReplaySkips{Total: 3}},
	} {
		setGuardRulesHeight(t, c.rules)
		replayed, skips, err := replayTaskStateFromBlocksCounted(chain.NewTaskStateStore(), blocks)
		if err != nil || replayed != 1 || skips != c.want {
			t.Fatalf("rules height %d: replayed %d, skips %+v, err %v; want 1, %+v", c.rules, replayed, skips, err, c.want)
		}
		restored, err := evaluatePersistedState(chain.NewAccountStore(), blocks)
		if err != nil || restored.taskSkips != c.want || restored.taskActions != 1 {
			t.Fatalf("rules height %d: evaluatePersistedState skips %+v, err %v", c.rules, restored.taskSkips, err)
		}
		if n, err := replayTaskStateFromBlocks(chain.NewTaskStateStore(), blocks); err != nil || n != 1 {
			t.Fatalf("replayTaskStateFromBlocks: %d, %v", n, err)
		}
	}
}

// guardLiveChain seals blocks as a node's live path does: each block's txs
// through EnrollmentAwareApplier.ApplyTx at the block's height (task actions
// signed, as R3 requires from the rc1120 height), the root read at the height
// as the producer reads it. accountsAt[i] is the account snapshot after block
// i, the file a node would hold with tip i.
type guardLiveChain struct {
	t          *testing.T
	accounts   *chain.AccountStore
	tasks      *chain.TaskStateStore
	aware      *chain.EnrollmentAwareApplier
	height     uint64
	blocks     []*chain.Block
	accountsAt []*chain.AccountStore
}

func newGuardLiveChain(t *testing.T, funded ...string) *guardLiveChain {
	t.Helper()
	accounts := chain.NewAccountStore()
	for _, a := range funded {
		accounts.Credit(a, 100)
	}
	tasks := chain.NewTaskStateStore()
	aware := chain.NewEnrollmentAwareApplier(accounts, nil)
	aware.SetTaskStateStore(tasks)
	aware.SetStreamStateStore(chain.NewStreamStateStore())
	aware.SetRecoveryCapsuleStateStore(chain.NewRecoveryCapsuleStateStore())
	aware.SetPulseStateStore(chain.NewPulseStateStore())
	g := &guardLiveChain{t: t, accounts: accounts, tasks: tasks, aware: aware}
	aware.SetHeightFn(func() uint64 { return g.height })
	return g
}

func (g *guardLiveChain) seal(txs ...*mempool.Tx) *chain.Block {
	g.t.Helper()
	h := uint64(len(g.blocks))
	g.height = h
	for _, tx := range txs {
		if err := g.aware.ApplyTx(tx); err != nil {
			g.t.Fatalf("height %d tx %s: %v", h, tx.ID, err)
		}
	}
	g.aware.SetStateRootHeight(h)
	prev := ""
	if h > 0 {
		prev = g.blocks[h-1].Hash
	}
	blk := &chain.Block{Height: h, PrevHash: prev, Timestamp: time.Date(2026, 11, 23, 0, 0, int(h), 0, time.UTC),
		Transactions: txs, StateRoot: g.aware.StateRoot(), ProducerID: "guard-test"}
	blk.Hash = chain.ComputeBlockHash(blk)
	g.blocks = append(g.blocks, blk)
	g.accountsAt = append(g.accountsAt, g.accounts.Clone())
	return blk
}

func guardTaskTx(t *testing.T, w *guardWallet, id, action string, amount float64, nonce uint64) *mempool.Tx {
	return w.taskTx(t, chain.TaskAction{ID: id, TaskID: "task-1", Action: action, Amount: amount, Nonce: nonce,
		Timestamp: "2026-11-23T00:00:00Z"})
}

// A node whose task replay guards differ
// from what the journal rebuilds. Here the node applied two actions no block
// holds (a stake and its unstake, nonce 0, so no sender nonce) before the
// height; after alice's next action its task state is the journal's again, and
// only its action IDs hold two more. Below the rc1120 height every root
// matches, so a restore cannot see it. From the rc1120 height the tip's root commits the guards, the
// restore's root no longer matches, and the boot is refused.
func TestRestoreSeesTaskGuardsThatDiffer(t *testing.T) {
	const h = 4
	for _, rules := range []uint64{0, h} {
		t.Run(fmt.Sprintf("rules=%d", rules), func(t *testing.T) {
			setGuardRulesHeight(t, rules)
			alice, bob := newGuardWallet(t), newGuardWallet(t)
			g := newGuardLiveChain(t, alice.address, bob.address)
			g.seal()
			g.seal(guardTaskTx(t, alice, "a-stake", "stake", 5, 0))
			g.seal(guardTaskTx(t, alice, "a-start", "start", 0, 1))
			g.seal(guardTaskTx(t, bob, "b-stake", "stake", 2, 0))
			for _, p := range []struct{ id, action string }{{"phantom-stake", "stake"}, {"phantom-unstake", "unstake"}} {
				if err := g.tasks.ApplyHistoricalTx(guardTaskTx(t, alice, p.id, p.action, 1, 0), h-1); err != nil {
					t.Fatal(err)
				}
			}
			g.seal(guardTaskTx(t, alice, "a-stop", "stop", 0, 2))
			g.seal(guardTaskTx(t, bob, "b-start", "start", 0, 1))
			for tip := 1; tip < len(g.blocks); tip++ {
				restored, err := evaluatePersistedState(g.accountsAt[tip].Clone(), g.blocks[:tip+1])
				if err != nil {
					t.Fatal(err)
				}
				if match, want := restored.stateRoot == g.blocks[tip].StateRoot, !chain.RC1120RulesActiveAt(uint64(tip)); match != want {
					t.Fatalf("tip %d: restore root matches %v, want %v", tip, match, want)
				}
			}
			path := filepath.Join(t.TempDir(), "qsdm_chain.ndjson")
			writeRecoveryJournal(t, path, g.blocks)
			last := len(g.blocks) - 1
			_, err := reconcilePersistedStateTail(path, g.accountsAt[last].Clone(), g.blocks, time.Now())
			if rules == 0 {
				if err != nil {
					t.Fatalf("rules off: %v (today the restore accepts it)", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "matches no block") {
				t.Fatalf("rules from %d: %v, want the boot refused", rules, err)
			}
		})
	}
}

// findPersistedSnapshotBlock reads each block's root at its own height, so an
// account snapshot that stopped at a block at or above the height is found and
// the tail after it archived; every committed tip restores as it is.
func TestFindPersistedSnapshotBlockReadsEachRootAtItsHeight(t *testing.T) {
	const h = 3
	setGuardRulesHeight(t, h)
	alice := newGuardWallet(t)
	g := newGuardLiveChain(t, alice.address)
	g.seal()
	for i, action := range []string{"stake", "start", "stop", "start", "stop"} {
		amount := 0.0
		if action == "stake" {
			amount = 5
		}
		g.seal(guardTaskTx(t, alice, fmt.Sprintf("a-%d", i), action, amount, uint64(i)))
	}
	for tip := range g.blocks {
		r, err := reconcilePersistedStateTail(filepath.Join(t.TempDir(), "unused.ndjson"), g.accountsAt[tip].Clone(), g.blocks[:tip+1], time.Now())
		if err != nil || r.recovered {
			t.Fatalf("tip %d: recovered=%v err=%v", tip, r.recovered, err)
		}
	}
	for _, k := range []int{h - 1, h, h + 1} {
		match, err := findPersistedSnapshotBlock(g.accountsAt[k].Clone(), g.blocks)
		if err != nil || match != k {
			t.Fatalf("accounts at %d: match %d, err %v", k, match, err)
		}
		path := filepath.Join(t.TempDir(), "qsdm_chain.ndjson")
		writeRecoveryJournal(t, path, g.blocks)
		r, err := reconcilePersistedStateTail(path, g.accountsAt[k].Clone(), g.blocks, time.Now())
		if err != nil || !r.recovered || r.blocks[len(r.blocks)-1].Height != uint64(k) || r.discardedTail != len(g.blocks)-1-k {
			t.Fatalf("accounts at %d: %+v, err %v", k, r, err)
		}
	}
}

// Every restore root check reads a tip at or above the rc1120 height at the
// tip's height, with or without a transition; below it, and with the height
// unset, nothing changes.
func TestTransitionStateRootHeightFromTheRC1120Height(t *testing.T) {
	policy := &producerpolicy.Transition{Version: 1, CheckpointHeight: 99, EffectiveHeight: 100,
		HistoricalSignatureHeight: 1, HistoricalProducer: "hist", ReplacementProducer: "repl"}
	if policy.FirstHandoverHeight() != 100 {
		t.Fatalf("first handover %d", policy.FirstHandoverHeight())
	}
	for _, c := range []struct {
		rules  uint64
		policy *producerpolicy.Transition
		tip    uint64
		want   uint64
	}{
		{0, nil, 5, 0}, {0, nil, 1_400_000, 0}, {0, policy, 99, 0}, {0, policy, 100, 100},
		{50, nil, 49, 0}, {50, nil, 50, 50}, {50, nil, 51, 51},
		{150, policy, 99, 0}, {150, policy, 120, 120}, {150, policy, 151, 151},
		{50, policy, 60, 60}, // a rules height below the hand-over: the block's own height, as the live path reads it
	} {
		setGuardRulesHeight(t, c.rules)
		if got := transitionStateRootHeight(c.policy, &chain.Block{Height: c.tip}); got != c.want {
			t.Fatalf("rules %d, transition %v, tip %d: %d, want %d", c.rules, c.policy != nil, c.tip, got, c.want)
		}
	}
	if transitionStateRootHeight(nil, nil) != 0 {
		t.Fatal("no tip")
	}
}

// main's tip check reads the root at the tip's height without a transition
// too (it used to set it only under a transition); the replay tools' restore
// does the same.
func TestMainTipCheckReadsTheRootAtTheTipHeight(t *testing.T) {
	squash := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	src := squash(rc1113MainSource(t))
	const tipCheck = "if tip, ok := adminProducer.LatestBlock(); ok {"
	const set = "v2Wired.Aware.SetStateRootHeight(transitionStateRootHeight(cfg.ProducerTransition, tip))"
	i, j := strings.Index(src, tipCheck), strings.Index(src, set)
	if strings.Count(src, set) != 1 || i < 0 || j < i {
		t.Fatalf("main.go: %q not found once after the tip check", set)
	}
	between := src[i+len(tipCheck) : j]
	if strings.Contains(between, "if ") || !strings.HasPrefix(strings.TrimSpace(src[j+len(set):]), "if stateRoot := v2Wired.StateApplier.StateRoot(); stateRoot != tip.StateRoot {") {
		t.Fatalf("main.go: the tip check does not set the root height unconditionally right before it reads the root: %q", between)
	}
	raw, err := os.ReadFile("hl1_replay.go")
	if err != nil {
		t.Fatal(err)
	}
	replay := squash(string(raw))
	const rset = "s.v2.Aware.SetStateRootHeight(transitionStateRootHeight(s.transition, tip)) if root := s.v2.StateApplier.StateRoot(); root != tip.StateRoot {"
	if strings.Count(replay, rset) != 1 || strings.Contains(replay, "if s.transition != nil { s.v2.Aware.SetStateRootHeight") {
		t.Fatal("hl1_replay.go restore: the root height is not set unconditionally before the root check")
	}
}
