package chain

// A task transaction no longer copies the whole account
// store and the whole task store to undo a failure (task_state.go
// applyEconomicTx). These tests run the old code (applyEconomicTx as it was,
// copied below as the reference) and the new code side by side on random
// task-transaction sequences and require the same error, the same accounts,
// the same task state (tasks, action IDs, task nonces, pooled settlement
// maps, the rc1120 guard log) and the same roots after every step; and they
// time both.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/edgepool"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// legacyTaskRestores counts the reference's restores (a failure after the
// sender was charged), for the coverage floors.
var legacyTaskRestores int

// legacyApplyEconomicTx is TaskStateStore.applyEconomicTx as it was before the
// undo, unchanged apart from its name, its receiver as a parameter and the
// restore counter.
func legacyApplyEconomicTx(s *TaskStateStore, tx *mempool.Tx, accounts *AccountStore, currentHeight uint64) error {
	if accounts == nil {
		return errors.New("chain: nil AccountStore for task action")
	}
	action, err := DecodeTaskActionTx(tx)
	if err != nil {
		return err
	}
	if tx.Fee < 0 {
		return errors.New("chain: task action fee cannot be negative")
	}

	charge := tx.Fee
	release := 0.0
	claimReward := 0.0
	switch action.Action {
	case "stake":
		if action.Amount <= 0 {
			return errors.New("chain: stake action amount must be positive")
		}
		charge += action.Amount
	case "fund":
		if action.Amount <= 0 {
			return errors.New("chain: fund action amount must be positive")
		}
		charge += action.Amount
	case "unstake", "withdraw":
		if action.Amount <= 0 {
			return errors.New("chain: unstake/withdraw action amount must be positive")
		}
		locked := s.ParticipantStake(action.TaskID, action.Sender)
		if locked < action.Amount {
			return fmt.Errorf("%w: have %.8f, need %.8f", ErrInsufficientTaskStake, locked, action.Amount)
		}
		release = action.Amount
	case "claim":
		claimReward = s.ClaimableReward(action)
		if claimReward <= 0 {
			return ErrNoTaskReward
		}
	}

	accountSnapshot := accounts.Clone()
	taskSnapshot := s.ChainReplayClone()
	restore := func(cause error) error {
		legacyTaskRestores++
		accounts.RestoreFrom(accountSnapshot)
		if taskSnapshot != nil {
			_ = s.RestoreFromChainReplay(taskSnapshot)
		}
		return cause
	}

	if err := accounts.ChargeAndBumpNonce(action.Sender, charge, tx.Nonce); err != nil {
		return err
	}
	settlement, err := s.applyAction(action, false, true, currentHeight)
	if err != nil {
		return restore(err)
	}
	if release > 0 {
		accounts.Credit(action.Sender, release)
	}
	if claimReward > 0 {
		accounts.Credit(action.Sender, claimReward)
	}
	if settlement != nil {
		accounts.Credit(settlement.Proof.ContributorWallet, settlement.ContributorAmount)
		accounts.Credit(settlement.Proof.MotherHiveWallet, settlement.MotherHiveAmount)
		accounts.Credit(settlement.Proof.EcosystemWallet, settlement.EcosystemAmount)
	}
	return nil
}

// taskWorld is one copy of the state the differential test drives.
type taskWorld struct {
	accounts *AccountStore
	tasks    *TaskStateStore
	legacy   bool
}

// apply is the economic task path at height h (h 0: ApplyEconomicTx).
func (w *taskWorld) apply(tx *mempool.Tx, h uint64) error {
	if w.legacy {
		return legacyApplyEconomicTx(w.tasks, tx, w.accounts, h)
	}
	if h == 0 {
		return w.tasks.ApplyEconomicTx(tx, w.accounts)
	}
	return w.tasks.ApplyEconomicTxAtHeight(tx, w.accounts, h)
}

// sameTaskWorlds fails unless the two copies hold exactly the same state.
func sameTaskWorlds(t *testing.T, step string, a, b *taskWorld) {
	t.Helper()
	if a.accounts.StateRoot() != b.accounts.StateRoot() {
		t.Fatalf("%s: account state root differs", step)
	}
	if !reflect.DeepEqual(a.accounts.AllAccounts(), b.accounts.AllAccounts()) {
		t.Fatalf("%s: accounts differ", step)
	}
	if a.tasks.StateRoot() != b.tasks.StateRoot() {
		t.Fatalf("%s: task state root differs", step)
	}
	if !reflect.DeepEqual(a.tasks.AllTasks(), b.tasks.AllTasks()) {
		t.Fatalf("%s: tasks differ", step)
	}
	for name, pair := range map[string][2]any{
		"action IDs": {a.tasks.actionIDs, b.tasks.actionIDs}, "task nonces": {a.tasks.senderNonce, b.tasks.senderNonce},
		"relay bindings":   {a.tasks.pooledRelayBindings, b.tasks.pooledRelayBindings},
		"settled proofs":   {a.tasks.settledPooledProofs, b.tasks.settledPooledProofs},
		"settled receipts": {a.tasks.settledPooledReceipts, b.tasks.settledPooledReceipts},
	} {
		if !reflect.DeepEqual(pair[0], pair[1]) {
			t.Fatalf("%s: %s differ", step, name)
		}
	}
	if a.tasks.guard != b.tasks.guard || a.tasks.GuardBase() != b.tasks.GuardBase() {
		t.Fatalf("%s: the rc1120 guard log differs", step)
	}
}

// sameTaskError compares two errors; the resource-proof reuse error names the
// first prior round found in map order, so only its class is compared.
func sameTaskError(a, b error) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	const reuse = "chain: resource worker proof was already submitted in round "
	if strings.HasPrefix(a.Error(), reuse) && strings.HasPrefix(b.Error(), reuse) {
		return true
	}
	return a.Error() == b.Error()
}

// taskDiffStats counts what the random sequences exercised, so the test can
// require coverage of every undo path.
type taskDiffStats struct {
	ok, failed    map[string]int
	afterCharge   map[string]int // failed after the sender was charged: the undo ran
	newTaskUndone int            // ... on a task that did not exist before
	guardSteps    int            // transactions at or above the rc1120 height (the guard log notes writes)
	samples       map[string]bool
}

func runTaskDifferential(t *testing.T, seed int64, steps int, cov *taskDiffStats) {
	rng := rand.New(rand.NewSource(seed))
	base := uint64(1_149_985) // crosses the manager-only migrate height
	if seed%2 == 0 {
		base = 1_189_985 // crosses the Relay-settlement-scope and custom-task-pay heights
	}
	prev1120, prev1113 := RC1120RulesHeight(), RC1113RulesHeight()
	t.Cleanup(func() { SetRC1120RulesHeight(prev1120); SetRC1113RulesHeight(prev1113) })
	SetRC1120RulesHeight(0)
	if seed%4 != 3 { // the guard log begins inside the run
		SetRC1120RulesHeight(base + uint64(40+rng.Intn(100)))
	}
	SetRC1113RulesHeight(0)
	if seed%3 != 0 {
		SetRC1113RulesHeight(base + uint64(rng.Intn(60)))
	}

	oldW := &taskWorld{accounts: NewAccountStore(), tasks: NewTaskStateStore(), legacy: true}
	newW := &taskWorld{accounts: NewAccountStore(), tasks: NewTaskStateStore()}
	worlds := []*taskWorld{oldW, newW}

	senders := make([]string, 6)
	for i := range senders {
		senders[i] = fmt.Sprintf("%064x", 0x51+i)
	}
	ghost := fmt.Sprintf("%064x", 0x99) // no account: refused before any charge
	relay := newV2Settler(t, byte(0x40+seed))
	for _, w := range worlds {
		for i, s := range senders {
			w.accounts.Credit(s, float64(i)*4+0.3)
		}
		w.accounts.Credit(v2Mother, 2)
		registerPooledTask(t, w.tasks, "qsdm-edge-worker", relay.relay, relay.now)
		if err := w.tasks.ApplyActions([]TaskAction{
			{ID: "setup-stake", Sender: v2Mother, TaskID: "qsdm-edge-worker", Action: "stake", Amount: 1.5, Timestamp: relay.now.Format(time.RFC3339Nano)},
			{ID: "setup-fund", Sender: "sponsor", TaskID: "qsdm-edge-worker", Action: "fund", Amount: 3, Timestamp: relay.now.Format(time.RFC3339Nano)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	sameTaskWorlds(t, "setup", oldW, newW)

	h := base
	n := 0
	nextID := func(p string) string { n++; return fmt.Sprintf("%s-%d-%d", p, seed, n) }
	var applied []string // IDs of applied actions, for duplicates
	ts := relay.now.Add(time.Second).Format(time.RFC3339Nano)
	nonceOf := func(addr string) uint64 {
		if acc, ok := oldW.accounts.Get(addr); ok {
			return acc.Nonce
		}
		return 0
	}
	mk := func(sender, taskID, action string, amount float64, payload string) *mempool.Tx {
		nonce := nonceOf(sender)
		if rng.Intn(14) == 0 {
			nonce += uint64(1 + rng.Intn(2)) // not the account's nonce: refused before the charge
		}
		fee := 0.0
		switch rng.Intn(10) {
		case 0:
			fee = 0.001
		case 1:
			if rng.Intn(4) == 0 {
				fee = -0.1
			}
		}
		a := TaskAction{ID: nextID("ta"), Sender: sender, TaskID: taskID, Action: action, Amount: amount,
			Payload: payload, Nonce: nonce, Timestamp: ts}
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		return &mempool.Tx{ID: a.ID, Sender: sender, Nonce: nonce, Fee: fee, ContractID: TaskContractID, Payload: raw}
	}
	pickTask := func() string {
		switch r := rng.Intn(20); {
		case r < 5:
			return "custom-1"
		case r < 8:
			return "custom-2"
		case r < 11:
			return "cat-1"
		case r < 13:
			return "cat-2"
		case r < 15:
			return "qsdm-edge-worker"
		}
		return nextID("fresh") // a task nobody used yet: its record is created by the action
	}
	digest := func(k int) string {
		d := sha256.Sum256([]byte(fmt.Sprintf("work-%d-%d", seed, k)))
		return hex.EncodeToString(d[:])
	}
	receiptN := 0
	freshProof := func(round, slot uint64, v2 bool) edgepool.PoolProof {
		receiptN++
		id := fmt.Sprintf("%064x", uint64(seed)<<32|uint64(receiptN))
		if v2 {
			return relay.v2(t, []edgepool.SettlementReceipt{{ReceiptID: id, Digest: digest(-receiptN), Units: 100}}, false,
				"qsdm-edge-worker", round, slot, 0.05, nil)
		}
		return relay.sign(t, relay.base([]string{id}, 100, digest(-receiptN)), edgepool.SettlementProofID,
			edgepool.SettlementProofCanonicalBytes)
	}
	var lastProof *edgepool.PoolProof
	manifestVersion := func(taskID string) uint64 {
		if task, ok := oldW.tasks.GetTask(taskID); ok && task.Manifest != nil {
			return task.Manifest.Version
		}
		return 0
	}

	for i := 0; i < steps; i++ {
		var tx *mempool.Tx
		kind := ""
		sender := senders[rng.Intn(len(senders))]
		if rng.Intn(25) == 0 {
			sender = ghost
		}
		task := pickTask()
		switch r := rng.Intn(100); {
		case r < 13:
			kind = "stake"
			tx = mk(sender, task, kind, []float64{0.1, 0.5, 1, 1.5, 3, 40, -1, 0}[rng.Intn(8)], "")
		case r < 20:
			kind = "fund"
			tx = mk(sender, task, kind, []float64{0.05, 0.5, 2, 40, 0}[rng.Intn(5)], "")
		case r < 27:
			kind = []string{"unstake", "withdraw"}[rng.Intn(2)]
			tx = mk(sender, task, kind, []float64{0.1, 0.5, 1, 5, -1}[rng.Intn(5)], "")
		case r < 36:
			kind = "start" // refused without stake, after the charge, and on a new task after its record was created
			tx = mk(sender, task, kind, 0, "")
		case r < 40:
			kind = "stop"
			tx = mk(sender, task, kind, 0, "")
		case r < 56:
			kind = "submit"
			round := h/60 + uint64(rng.Intn(3))
			reward := []float64{0, 0, 0.05, 0.3}[rng.Intn(4)]
			var payload string
			if task == "qsdm-edge-worker" || rng.Intn(4) == 0 {
				task = "qsdm-edge-worker"
				d := digest(rng.Intn(6)) // reused across rounds now and then: refused
				payload = fmt.Sprintf(`{"round":%d,"slot":%d,"source":"qsdm-edge-worker-cpu","resource":"cpu","submission_value":%q,"reward_amount":%v,"proof":{"algorithm":"sha256-iterated","units":50000,"digest":%q}}`,
					round, h, d, []float64{0, 0.05, 0.08}[rng.Intn(3)], d)
				if rng.Intn(8) == 0 {
					payload = `{"round":1,"resource":"cpu","proof":` // not JSON
				}
			} else {
				payload = fmt.Sprintf(`{"round":%d,"slot":%d,"submission_value":"v-%d","reward_amount":%v}`, round, h, rng.Intn(5), reward)
			}
			tx = mk(sender, task, kind, 0, payload)
		case r < 62:
			kind = "claim"
			payload := ""
			if rng.Intn(2) == 0 {
				payload = fmt.Sprintf(`{"round":%d}`, h/60+uint64(rng.Intn(2)))
			}
			tx = mk(sender, task, kind, 0, payload)
		case r < 66:
			kind = "migrate"
			from, to := "cat-1", "cat-2"
			if rng.Intn(2) == 0 {
				from, to = task, []string{"cat-1", "cat-2", "custom-1"}[rng.Intn(3)]
			}
			if rng.Intn(2) == 0 {
				sender = senders[0] // the manager of cat-1 and cat-2
			}
			task = from
			tx = mk(sender, from, kind, 0, fmt.Sprintf(`{"migrated_to":%q}`, to))
		case r < 74:
			kind = "catalog"
			action := []string{TaskActionCatalogRegister, TaskActionCatalogUpdate, TaskActionCatalogPause, TaskActionCatalogResume}[rng.Intn(4)]
			task = []string{"cat-1", "cat-2", "cat-1", nextID("fresh"), "qsdm-system-miner"}[rng.Intn(5)]
			if rng.Intn(3) != 0 {
				sender = senders[0]
			}
			version := uint64(1)
			if action == TaskActionCatalogUpdate {
				version = manifestVersion(task) + uint64(rng.Intn(3)) // +0 or +2: refused
			}
			payload := ""
			if action == TaskActionCatalogRegister || action == TaskActionCatalogUpdate {
				payload = testTaskManifest(t, task, sender, version)
				if rng.Intn(10) == 0 {
					payload = `{"schema_version":1}`
				}
			}
			tx = mk(sender, task, action, 0, payload)
		case r < 78:
			kind = "unsupported"
			tx = mk(sender, task, "dance", 0, "")
		case r < 82:
			kind = "duplicate"
			if len(applied) == 0 {
				continue
			}
			tx = mk(sender, task, "stop", 0, "")
			var a TaskAction
			_ = json.Unmarshal(tx.Payload, &a)
			a.ID = applied[rng.Intn(len(applied))] // an applied action's ID: refused after the charge
			tx.ID = a.ID
			tx.Payload, _ = json.Marshal(a)
		case r < 92:
			kind = "settle"
			sender, task = v2Mother, "qsdm-edge-worker"
			slot := h
			round := slot / 60
			v2 := RC1120RulesActiveAt(h)
			var proof edgepool.PoolProof
			switch q := rng.Intn(10); {
			case q < 6 || lastProof == nil:
				proof = freshProof(round, slot, v2)
			case q < 7:
				proof = *lastProof // consumed already, or settled in another round
			case q < 8:
				slot, round = h-10, (h-10)/60 // outside the slot window
				proof = freshProof(round, slot, v2)
			case q < 9:
				proof = freshProof(round, slot, v2)
				round++ // the payload names another round
			default:
				proof = freshProof(round, slot, !v2) // the other version
			}
			lastProof = &proof
			tx = pooledSubmitTx(t, nextID("settle"), nonceOf(v2Mother), round, slot, proof, 0.05, relay.now.Add(time.Second))
		default: // blocks pass (a settlement round is 60 blocks)
			h += uint64(1 + rng.Intn(30))
			continue
		}

		height := h
		if rng.Intn(25) == 0 && kind != "settle" {
			height = 0 // ApplyEconomicTx: no height
		}
		step := fmt.Sprintf("seed %d step %d (h %d, %s %s on %s)", seed, i, height, kind, tx.ID, task)
		taskExisted := false
		if _, ok := oldW.tasks.GetTask(task); ok {
			taskExisted = true
		}
		restores := legacyTaskRestores
		errOld := oldW.apply(tx, height)
		errNew := newW.apply(tx, height)
		if !sameTaskError(errOld, errNew) {
			t.Fatalf("%s: errors differ: old %v, new %v", step, errOld, errNew)
		}
		sameTaskWorlds(t, step, oldW, newW)
		if height != 0 && RC1120RulesActiveAt(height) {
			cov.guardSteps++
		}
		if errOld == nil {
			cov.ok[kind]++
			var a TaskAction
			_ = json.Unmarshal(tx.Payload, &a)
			applied = append(applied, a.ID)
			continue
		}
		cov.failed[kind]++
		if legacyTaskRestores != restores {
			cov.afterCharge[kind]++
			if !taskExisted {
				cov.newTaskUndone++
			}
		}
		if len(cov.samples) < 40 {
			msg := errOld.Error()
			if len(msg) > 90 {
				msg = msg[:90]
			}
			cov.samples[msg] = true
		}
	}
}

func TestTaskEconomicUndoMatchesWholeStoreCopy(t *testing.T) {
	cov := &taskDiffStats{ok: map[string]int{}, failed: map[string]int{}, afterCharge: map[string]int{}, samples: map[string]bool{}}
	for seed := int64(1); seed <= 8; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) { runTaskDifferential(t, seed, 700, cov) })
	}
	t.Logf("ok %v", cov.ok)
	t.Logf("failed %v", cov.failed)
	t.Logf("failed after the charge (undone) %v; on a task that did not exist before %d; transactions with the guard log on %d",
		cov.afterCharge, cov.newTaskUndone, cov.guardSteps)
	for s := range cov.samples {
		t.Logf("failure, e.g.: %s", s)
	}
	// Floors well under what the runs reach, so the test cannot pass while
	// skipping a path: each kind applied and refused, refusals after the
	// charge for each kind that has them, on tasks that did not exist, with
	// the guard log on.
	for kind, min := range map[string]int{"stake": 40, "fund": 30, "unstake": 5, "withdraw": 5, "start": 20, "stop": 20,
		"submit": 40, "claim": 3, "migrate": 3, "catalog": 10, "settle": 20} {
		if cov.ok[kind] < min || cov.failed[kind] < min/3+1 {
			t.Fatalf("%s: %d applied, %d failed: the sequences must exercise both", kind, cov.ok[kind], cov.failed[kind])
		}
	}
	for kind, min := range map[string]int{"start": 20, "submit": 20, "unsupported": 20, "duplicate": 20, "settle": 20, "migrate": 3} {
		if cov.afterCharge[kind] < min {
			t.Fatalf("%s: %d failures after the charge: the undo went untested", kind, cov.afterCharge[kind])
		}
	}
	if cov.newTaskUndone < 50 || cov.guardSteps < 1000 {
		t.Fatalf("new-task undos %d, guard-log transactions %d: a path went untested", cov.newTaskUndone, cov.guardSteps)
	}
}

// A refused action on a task nobody used leaves no record behind, at once
// (the producer applies refused transactions to live state).
func TestTaskEconomicUndo_RefusedActionLeavesNoNewTask(t *testing.T) {
	sender := strings.Repeat("5", 64)
	store, accounts := NewTaskStateStore(), NewAccountStore()
	accounts.Credit(sender, 1)
	for _, c := range []struct{ action, payload string }{
		{"start", ""}, // no stake
		{"dance", ""}, // no such action
		{"submit", `{"round":1,"reward_amount":0.5}`},
	} {
		roots := store.StateRoot() + "/" + accounts.StateRoot()
		tx := taskActionTx(t, TaskAction{ID: "new-" + c.action, Sender: sender, TaskID: "never-used", Action: c.action,
			Payload: c.payload, Timestamp: "2026-11-23T00:00:00Z"})
		if err := store.ApplyEconomicTxAtHeight(tx, accounts, 1_200_000); err == nil {
			t.Fatalf("%s: applied", c.action)
		}
		if _, ok := store.GetTask("never-used"); ok || store.Count() != 0 {
			t.Fatalf("%s: the refused action left the task's record", c.action)
		}
		if got := store.StateRoot() + "/" + accounts.StateRoot(); got != roots {
			t.Fatalf("%s: the refused action changed state", c.action)
		}
	}
	// The boot replay keeps its behaviour: it leaves the record, as before.
	tx := taskActionTx(t, TaskAction{ID: "boot-start", Sender: sender, TaskID: "never-used", Action: "start", Timestamp: "2026-11-23T00:00:00Z"})
	if err := store.ApplyHistoricalTx(tx, 1_200_000); !errors.Is(err, ErrTaskActionRequiresStake) {
		t.Fatalf("boot replay: %v", err)
	}
	if _, ok := store.GetTask("never-used"); !ok {
		t.Fatal("the boot replay's behaviour changed: it no longer leaves the record")
	}
}

// benchTaskStores is n accounts and tasks×per stakes (every task with per
// participants), as a busy node holds them.
func benchTaskStores(b *testing.B, n, tasks, per int) (*TaskStateStore, *AccountStore) {
	b.Helper()
	store, accounts := NewTaskStateStore(), NewAccountStore()
	for i := 0; i < n; i++ {
		accounts.Credit(fmt.Sprintf("%064x", i), 10)
	}
	for k := 0; k < tasks; k++ {
		for p := 0; p < per; p++ {
			if err := store.ApplyAction(TaskAction{ID: fmt.Sprintf("s-%d-%d", k, p), Sender: fmt.Sprintf("%064x", (k*per+p)%n),
				TaskID: fmt.Sprintf("bench-task-%05d", k), Action: "stake", Amount: 1, Timestamp: "2026-11-23T00:00:00Z"}); err != nil {
				b.Fatal(err)
			}
		}
	}
	return store, accounts
}

func benchTaskTx(b *testing.B, n, tasks, per int, failing bool) {
	store, accounts := benchTaskStores(b, n, tasks, per)
	sender := fmt.Sprintf("%064x", 1)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		action := TaskAction{ID: fmt.Sprintf("bench-%d", i), Sender: sender, TaskID: "bench-task-00000", Action: "fund",
			Amount: 0.0001, Nonce: uint64(i), Timestamp: "2026-11-23T00:00:00Z"}
		if failing { // a start on a task nobody used: created, refused (no stake), undone; it repeats
			action = TaskAction{ID: "bench-fail", Sender: sender, TaskID: "bench-new", Action: "start", Timestamp: "2026-11-23T00:00:00Z"}
		}
		raw, _ := json.Marshal(action)
		err := store.ApplyEconomicTxAtHeight(&mempool.Tx{ID: action.ID, Sender: sender, Nonce: action.Nonce,
			ContractID: TaskContractID, Payload: raw}, accounts, 1_200_000)
		if (err != nil) != failing {
			b.Fatalf("tx %d: %v", i, err)
		}
	}
}

// 10k accounts and 1k tasks with 10 stakers each; a fund that applies, and a
// start on a new task that is refused after the charge.
func BenchmarkTaskEconomicTx_10kAccounts1kTasks(b *testing.B) {
	benchTaskTx(b, 10_000, 1_000, 10, false)
}
func BenchmarkTaskEconomicTx_10kAccounts1kTasksRefused(b *testing.B) {
	benchTaskTx(b, 10_000, 1_000, 10, true)
}
func BenchmarkTaskEconomicTx_1kAccounts100Tasks(b *testing.B) { benchTaskTx(b, 1_000, 100, 10, false) }
