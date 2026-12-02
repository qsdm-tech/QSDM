package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// The task and wallet-recovery state rebuilt through the boot path, as
// cmd/qsdm does at every start (replayTaskStateFromBlocksCounted,
// replayRecoveryCapsuleStateFromBlocks): each task action with
// ApplyHistoricalTx at its block's height, skipping exactly the three refusals
// the boot replay skips, and every other error refusing the boot. The guard
// maps it leaves (task_guards.go) are what a restarted node would commit from
// the rc1120 rules height; a skip at or above that height would
// make a node's guards differ from the chain's. TestTaskReplayMatchesQSDM pins
// the skipped errors against cmd/qsdm.

// skipClass names the boot replay's skips (cmd/qsdm replayTaskStateFromBlocksCounted).
func skipClass(err error) string {
	switch {
	case errors.Is(err, chain.ErrDuplicateTaskAction):
		return "duplicate_action_id"
	case errors.Is(err, chain.ErrTaskActionNonceReplay):
		return "nonce_replay"
	case errors.Is(err, chain.ErrTaskActionRequiresStake):
		return "start_without_stake"
	}
	return ""
}

type guardPoint struct {
	Height   uint64 `json:"after_block"`
	Tasks    string `json:"tasks"`
	Recovery string `json:"recovery"`
}

func (g *guardPoint) String() string {
	if g == nil {
		return "-"
	}
	return fmt.Sprintf("after block %d: tasks %s recovery %s", g.Height, g.Tasks, g.Recovery)
}

type taskReport struct {
	RC1120RulesHeight uint64            `json:"rc1120_rules_height"`
	TaskTxs           uint64            `json:"task_txs"`
	Applied           uint64            `json:"task_actions_applied"`
	Skips             map[string]uint64 `json:"skips_by_class"`
	SkipsTotal        uint64            `json:"skips"`
	SkipsByBand       []uint64          `json:"skips_by_band"`
	FirstSkip         *example          `json:"first_skip,omitempty"`
	LastSkip          *example          `json:"last_skip,omitempty"`
	Errors            uint64            `json:"replay_errors"`
	ErrorExamples     []string          `json:"replay_error_examples,omitempty"`
	RecoveryTxs       uint64            `json:"recovery_txs"`
	RecoveryApplied   uint64            `json:"recovery_applied"`
	RecoveryErrors    uint64            `json:"recovery_errors"`
	ActionIDs         int               `json:"guard_action_ids"`
	Senders           int               `json:"guard_senders"`
	RecoveryIDs       int               `json:"guard_recovery_action_ids"`
	Tasks             int               `json:"tasks"`
	PooledProofs      int               `json:"pooled_proofs_consumed"`
	PooledReceipts    int               `json:"pooled_receipts_consumed"`
	RelayBindings     int               `json:"relay_bindings"`
	TaskStateRoot     string            `json:"task_state_root"`
	GuardBaseMillis   float64           `json:"guard_base_ms_at_tip"`
	GuardLines        []*guardPoint     `json:"guard_bases"`
	// The tasks subcommand: the guard logs begin at GuardFrom.
	GuardFrom      uint64      `json:"guard_from,omitempty"`
	BaseBefore     *guardPoint `json:"guard_bases_before_guard_from,omitempty"`
	LogAtTip       *guardPoint `json:"guard_logs_at_tip,omitempty"`
	NotedTasks     uint64      `json:"task_actions_noted,omitempty"`
	NotedRecovery  uint64      `json:"recovery_actions_noted,omitempty"`
	SkipsFromGuard uint64      `json:"skips_from_guard_from"`
}

type taskReplay struct {
	o     *checkOptions
	store *chain.TaskStateStore
	rec   *chain.RecoveryCapsuleStateStore
	rep   *taskReport
	tip   uint64
}

func newTaskReplay(o *checkOptions) *taskReplay {
	return &taskReplay{o: o, store: chain.NewTaskStateStore(), rec: chain.NewRecoveryCapsuleStateStore(),
		rep: &taskReport{Skips: map[string]uint64{}, SkipsByBand: make([]uint64, len(o.bands)+1),
			RC1120RulesHeight: chain.RC1120RulesHeight(), GuardFrom: o.guardFrom}}
}

func (t *taskReplay) guardPoint(h uint64) *guardPoint {
	return &guardPoint{Height: h, Tasks: t.store.GuardBase(), Recovery: t.rec.GuardBase()}
}

// add replays one block's task and recovery-capsule transactions, in order.
func (t *taskReplay) add(blk *chain.Block) {
	r := t.rep
	h := blk.Height
	for i, tx := range blk.Transactions {
		if tx == nil {
			continue
		}
		switch tx.ContractID {
		case chain.TaskContractID:
			r.TaskTxs++
			err := t.store.ApplyHistoricalTx(tx, h)
			if err == nil {
				r.Applied++
				if t.o.guardFrom != 0 && h >= t.o.guardFrom {
					r.NotedTasks++
				}
				continue
			}
			if class := skipClass(err); class != "" {
				r.Skips[class]++
				r.SkipsTotal++
				r.SkipsByBand[bandOf(t.o.bands, h)]++
				ex := txExample(h, i, tx, []string{class}, err.Error())
				if r.FirstSkip == nil {
					r.FirstSkip = ex
				}
				r.LastSkip = ex
				if t.o.guardFrom != 0 && h >= t.o.guardFrom {
					r.SkipsFromGuard++
				}
				continue
			}
			r.Errors++
			if len(r.ErrorExamples) < t.o.maxExamples {
				r.ErrorExamples = append(r.ErrorExamples, fmt.Sprintf("height %d tx %s: %v", h, tx.ID, err))
			}
		case chain.RecoveryCapsuleContractID:
			r.RecoveryTxs++
			if err := t.rec.ApplyHistoricalTx(tx, h); err != nil {
				r.RecoveryErrors++
				if len(r.ErrorExamples) < t.o.maxExamples {
					r.ErrorExamples = append(r.ErrorExamples, fmt.Sprintf("recovery: height %d tx %s: %v", h, tx.ID, err))
				}
				continue
			}
			r.RecoveryApplied++
			if t.o.guardFrom != 0 && h >= t.o.guardFrom {
				r.NotedRecovery++
			}
		}
	}
	if h%guardLineEvery == 0 {
		r.GuardLines = append(r.GuardLines, t.guardPoint(h))
	}
	if t.o.guardFrom != 0 && h+1 == t.o.guardFrom {
		r.BaseBefore = t.guardPoint(h)
	}
	t.tip = h
}

func (t *taskReplay) finish(c *collector) *taskReport {
	r := t.rep
	if n := len(r.GuardLines); n == 0 || r.GuardLines[n-1].Height != t.tip {
		start := time.Now()
		g := t.guardPoint(t.tip)
		r.GuardBaseMillis = float64(time.Since(start).Microseconds()) / 1000
		r.GuardLines = append(r.GuardLines, g)
	}
	r.ActionIDs, r.Senders = t.store.GuardSizes()
	r.RecoveryIDs = t.rec.GuardSize()
	r.Tasks = t.store.Count()
	r.PooledProofs, r.PooledReceipts, r.RelayBindings = t.store.PooledSettlementSizes()
	r.TaskStateRoot = t.store.StateRoot()
	if r.Errors+r.RecoveryErrors > 0 {
		c.fail("boot replay: %d task and %d recovery-capsule transactions do not replay (a node refuses to boot on them)", r.Errors, r.RecoveryErrors)
	}
	if t.o.guardFrom != 0 {
		if t.o.guardFrom <= c.rep.Journal.FirstHeight || t.o.guardFrom > t.tip {
			c.fail("-guard-from %d is not inside the journal (%d..%d]", t.o.guardFrom, c.rep.Journal.FirstHeight, t.tip)
		}
		// GuardRoot begins a log not yet begun, from the maps as they stand,
		// as the state root would at the tip.
		r.LogAtTip = &guardPoint{Height: t.tip, Tasks: t.store.GuardRoot(), Recovery: t.rec.GuardRoot()}
		if r.SkipsFromGuard > 0 {
			c.fail("boot replay: %d committed task actions at or above %d were skipped: a restarted node's guard log would differ from the live one", r.SkipsFromGuard, t.o.guardFrom)
		}
	}
	return r
}

func (r *taskReport) print(p func(string, ...any)) {
	p("== task and recovery-capsule state through the boot path (ApplyHistoricalTx) ==")
	p("rc1120 rules height       %d", r.RC1120RulesHeight)
	p("task transactions         %d: applied %d, skipped %d %v, replay errors %d", r.TaskTxs, r.Applied, r.SkipsTotal, r.Skips, r.Errors)
	p("skips by band             %v", r.SkipsByBand)
	if r.SkipsTotal > 0 {
		p("    first skip: %s", r.FirstSkip)
		p("    last skip:  %s", r.LastSkip)
	}
	p("recovery capsule txs      %d: applied %d, errors %d", r.RecoveryTxs, r.RecoveryApplied, r.RecoveryErrors)
	for _, e := range r.ErrorExamples {
		p("    replay error: %s", e)
	}
	p("guard map sizes at tip    task action IDs %d, task senders %d, recovery action IDs %d (GuardBase %.1f ms)", r.ActionIDs, r.Senders, r.RecoveryIDs, r.GuardBaseMillis)
	p("tasks %d; pooled proofs consumed %d, pooled receipts %d, relay bindings %d", r.Tasks, r.PooledProofs, r.PooledReceipts, r.RelayBindings)
	p("task state root at tip    %s", r.TaskStateRoot)
	for _, g := range r.GuardLines {
		p("replay guards %s", g)
	}
	if r.GuardFrom != 0 {
		p("guard logs from           %d: noted %d task and %d recovery actions; skips from there %d", r.GuardFrom, r.NotedTasks, r.NotedRecovery, r.SkipsFromGuard)
		p("guard bases before it     %s", r.BaseBefore)
		p("guard logs at tip         %s", r.LogAtTip)
	}
}
