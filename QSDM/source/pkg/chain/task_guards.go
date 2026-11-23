package chain

// task_guards.go: the task and wallet-recovery replay guards in the block
// state root (the rc1120 rules).
//
// TaskStateStore.actionIDs and .senderNonce, and RecoveryCapsuleStateStore
// .actionIDs, decide whether an action may apply (a repeated action ID or a
// used task nonce is refused). From the rc1120 rules height the block state
// root commits them, so two nodes with one root agree about every action: EnrollmentAwareApplier.StateRoot folds
// both stores' GuardRoot in last, after every other fold, so each root below
// the height stays byte-identical.
//
// Hashing the sorted maps for every root would cost O(N log N), and N grows
// with every task action ever applied (free ones included). Each store keeps
// a guard log instead: an accumulator that starts, at its first use at or
// above the height, from the hash of its maps as they stand (the state at the
// end of the block before the height, because every write from the height on
// is noted BEFORE it is made), and folds in each later write. The root so
// commits the maps at the height and every write since, which determine them.
//
// The log is part of the store's state: ChainReplayClone and
// RestoreFromChainReplay carry it, and the boot replay (ApplyHistoricalTx with
// each block's height) rebuilds it as the live path builds it. A committed
// action the boot replay skips at or above the height (cmd/qsdm counts them)
// leaves this node's log, and so its root, different from the chain's: the
// restore's tip root check then refuses the boot. Below the height nothing is
// noted and no root changes.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"io"
	"sort"
)

const (
	taskGuardsDomain     = "qsdm/task-guards/v1\x00"
	recoveryGuardsDomain = "qsdm/recovery-guards/v1\x00"
)

// putUvarint, putBytes and putU64 are the field encodings of the rc1120
// hashes: a count as an unsigned varint, a string as its length (varint) and
// its bytes, a number as 8 big-endian bytes. No field boundary can move.
func putUvarint(w io.Writer, v uint64) {
	var b [binary.MaxVarintLen64]byte
	_, _ = w.Write(b[:binary.PutUvarint(b[:], v)])
}

func putBytes[T string | []byte](w io.Writer, b T) {
	putUvarint(w, uint64(len(b)))
	_, _ = w.Write([]byte(b))
}

func putU64(w io.Writer, v uint64) {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	_, _ = w.Write(b[:])
}

// guardLog is a store's replay-guard accumulator, guarded by the store's
// lock. It is not started until its first use at or above the rc1120 rules
// height; acc is then the commitment.
type guardLog struct {
	init bool
	acc  [32]byte
}

// start begins the log from base unless it has begun.
func (g *guardLog) start(base func() [32]byte) {
	if !g.init {
		g.acc, g.init = base(), true
	}
}

// fold adds one write: acc = sha256(acc || the write's fields).
func (g *guardLog) fold(write func(h hash.Hash)) {
	h := sha256.New()
	h.Write(g.acc[:])
	write(h)
	copy(g.acc[:], h.Sum(nil))
}

func sortedGuardIDs(ids map[string]struct{}) []string {
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// taskGuardBase hashes a task store's guard maps: the action IDs, then each
// sender with its last nonce, both sorted.
func taskGuardBase(actionIDs map[string]struct{}, senderNonce map[string]uint64) [32]byte {
	h := sha256.New()
	h.Write([]byte(taskGuardsDomain))
	ids := sortedGuardIDs(actionIDs)
	putUvarint(h, uint64(len(ids)))
	for _, id := range ids {
		putBytes(h, id)
	}
	senders := make([]string, 0, len(senderNonce))
	for sender := range senderNonce {
		senders = append(senders, sender)
	}
	sort.Strings(senders)
	putUvarint(h, uint64(len(senders)))
	for _, sender := range senders {
		putBytes(h, sender)
		putU64(h, senderNonce[sender])
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// recoveryGuardBase hashes a recovery-capsule store's action IDs, sorted.
func recoveryGuardBase(actionIDs map[string]struct{}) [32]byte {
	h := sha256.New()
	h.Write([]byte(recoveryGuardsDomain))
	ids := sortedGuardIDs(actionIDs)
	putUvarint(h, uint64(len(ids)))
	for _, id := range ids {
		putBytes(h, id)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// noteGuardLocked records, at or above the rc1120 rules height, the guard
// write applyAction is about to make: actionID enters actionIDs and, when
// nonce is not zero, becomes sender's last nonce. It must run before the write
// so that a log starting here starts from the maps as they stood. s.mu is
// held.
func (s *TaskStateStore) noteGuardLocked(height uint64, actionID, sender string, nonce uint64) {
	if !RC1120RulesActiveAt(height) {
		return
	}
	s.guard.start(func() [32]byte { return taskGuardBase(s.actionIDs, s.senderNonce) })
	s.guard.fold(func(h hash.Hash) {
		putBytes(h, actionID)
		putBytes(h, sender)
		putU64(h, nonce)
	})
}

// GuardRoot is the task replay-guard commitment (hex) that the block state
// root folds in from the rc1120 rules height. A log not yet begun begins here,
// from the maps as they stand, as a note would: the root reads it only at or
// above the height, where every write has been noted. A nil store is an empty
// one.
func (s *TaskStateStore) GuardRoot() string {
	if s == nil {
		b := taskGuardBase(nil, nil)
		return hex.EncodeToString(b[:])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guard.start(func() [32]byte { return taskGuardBase(s.actionIDs, s.senderNonce) })
	return hex.EncodeToString(s.guard.acc[:])
}

// GuardBase is the hash of the task guard maps as they stand (hex): where a
// log beginning now would begin. It never begins the log, so shadow mode logs
// it below the height (two nodes can compare theirs before the root depends on
// it).
func (s *TaskStateStore) GuardBase() string {
	if s == nil {
		b := taskGuardBase(nil, nil)
		return hex.EncodeToString(b[:])
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	b := taskGuardBase(s.actionIDs, s.senderNonce)
	return hex.EncodeToString(b[:])
}

// noteGuardLocked is the recovery-capsule store's note: actionID is about to
// enter actionIDs. s.mu is held.
func (s *RecoveryCapsuleStateStore) noteGuardLocked(height uint64, actionID string) {
	if !RC1120RulesActiveAt(height) {
		return
	}
	s.guard.start(func() [32]byte { return recoveryGuardBase(s.actionIDs) })
	s.guard.fold(func(h hash.Hash) { putBytes(h, actionID) })
}

// GuardRoot is the recovery-capsule replay-guard commitment (hex), as
// TaskStateStore.GuardRoot. A nil store is an empty one.
func (s *RecoveryCapsuleStateStore) GuardRoot() string {
	if s == nil {
		b := recoveryGuardBase(nil)
		return hex.EncodeToString(b[:])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.guard.start(func() [32]byte { return recoveryGuardBase(s.actionIDs) })
	return hex.EncodeToString(s.guard.acc[:])
}

// GuardBase is the hash of the recovery-capsule action IDs as they stand
// (hex), as TaskStateStore.GuardBase.
func (s *RecoveryCapsuleStateStore) GuardBase() string {
	if s == nil {
		b := recoveryGuardBase(nil)
		return hex.EncodeToString(b[:])
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	b := recoveryGuardBase(s.actionIDs)
	return hex.EncodeToString(b[:])
}

// foldReplayGuards is the last fold of the block state root from the rc1120
// rules height: the root so far, then the task and recovery-capsule guard
// commitments.
func foldReplayGuards(root string, tasks *TaskStateStore, recovery *RecoveryCapsuleStateStore) string {
	h := sha256.New()
	h.Write([]byte("state:"))
	h.Write([]byte(root))
	h.Write([]byte("\nguards:"))
	h.Write([]byte(tasks.GuardRoot()))
	h.Write([]byte(":"))
	h.Write([]byte(recovery.GuardRoot()))
	return hex.EncodeToString(h.Sum(nil))
}

// RC1120GuardBases returns the guard bases of the task and recovery-capsule
// stores (GuardBase; a store not wired counts as empty). Shadow mode logs them
// below the rc1120 rules height.
func (a *EnrollmentAwareApplier) RC1120GuardBases() (tasks, recovery string) {
	return a.TaskStateStore().GuardBase(), a.RecoveryCapsuleStateStore().GuardBase()
}
