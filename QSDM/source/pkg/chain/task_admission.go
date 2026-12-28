package chain

import (
	"errors"
	"fmt"
	"strings"
)

// task_admission.go: which task actions may enter the mempool, by the tasks
// the chain holds.
//
// A task action pays no fee, and an applied one leaves state that is never
// removed. Two kinds of it cost their sender nothing and serve no one:
//   - an action other than a catalog one that names a task the chain does not
//     hold: applying it creates an empty task record (getOrCreateTaskLocked);
//   - any number of catalog entries registered by one wallet.
//
// Both are refused when they are submitted. This is an admission rule, not a
// consensus rule: a block that holds such an action is still valid, and the
// replay of old blocks is unchanged. Making it a rule for every node needs an
// activation height.

// ErrTaskUnknown refuses an action on a task the chain does not hold.
var ErrTaskUnknown = errors.New("chain: the chain holds no task with this id; a new task can be used once its registration is in a block")

// ErrTaskManagerFull refuses a catalog registration above
// TaskCatalogMaxPerManager.
var ErrTaskManagerFull = errors.New("chain: this wallet already manages the most tasks one wallet may register")

// TaskCatalogMaxPerManager is how many catalog tasks one wallet may register.
// TaskCatalogReservedManager has no limit.
const TaskCatalogMaxPerManager = 20

// builtinTaskWithoutManifest is the one task QSDM Hive ships that is neither a
// reserved catalog ID nor a resource task.
const builtinTaskWithoutManifest = "qsdm-system-pool-miner"

// TaskAdmissionView is what admission reads from the task store. Its methods
// run inside mempool.Add, so they must not call the pool or the producer.
type TaskAdmissionView interface {
	HasTask(taskID string) bool
	ManagedTaskCount(manager string) int
}

var _ TaskAdmissionView = (*TaskStateStore)(nil)

type taskAdmissionViewBox struct{ view TaskAdmissionView }

// SetTaskAdmissionView gives admission the task store. Without one, the rules
// of this file refuse nothing.
func (bp *BlockProducer) SetTaskAdmissionView(v TaskAdmissionView) {
	if bp == nil {
		return
	}
	if v == nil {
		bp.taskAdmissionView.Store(nil)
		return
	}
	bp.taskAdmissionView.Store(&taskAdmissionViewBox{v})
}

func isBuiltinTask(taskID string) bool {
	return IsReservedTaskCatalogID(taskID) || IsSystemResourceTask(taskID) || taskID == builtinTaskWithoutManifest
}

// checkTaskHeldAdmission applies the two rules of this file to one action.
func (bp *BlockProducer) checkTaskHeldAdmission(action TaskAction) error {
	if bp == nil {
		return nil
	}
	box := bp.taskAdmissionView.Load()
	if box == nil {
		return nil
	}
	if !isTaskCatalogAction(action.Action) {
		if isBuiltinTask(action.TaskID) || box.view.HasTask(action.TaskID) {
			return nil
		}
		return fmt.Errorf("%w: %q", ErrTaskUnknown, action.TaskID)
	}
	manager := strings.ToLower(strings.TrimSpace(action.Sender))
	if action.Action != TaskActionCatalogRegister || manager == TaskCatalogReservedManager {
		return nil
	}
	if n := box.view.ManagedTaskCount(manager); n >= TaskCatalogMaxPerManager {
		return fmt.Errorf("%w: %d of %d", ErrTaskManagerFull, n, TaskCatalogMaxPerManager)
	}
	return nil
}

// HasTask reports whether the store holds a record for taskID.
func (s *TaskStateStore) HasTask(taskID string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.tasks[taskID]
	return ok
}

// ManagedTaskCount returns how many catalog tasks manager has registered.
func (s *TaskStateStore) ManagedTaskCount(manager string) int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, t := range s.tasks {
		if t.Manifest != nil && t.Manifest.Manager == manager {
			n++
		}
	}
	return n
}
