package chain

import "github.com/blackbeardONE/QSDM/pkg/producerpolicy"

// history_scan.go: read-only views for the offline rc1120 history check
// (cmd/qsdm-rc1120-scan). Nothing here
// changes a rule, a state or a root: each function returns what the follower
// code already computes or holds.

// ValidateTransitionBlock is the check a follower under a producer
// transition makes of a block before anything else (TryAppendExternalBlock):
// the hand-over checkpoints, the producer the schedule names at the block's
// height, then the producer signature. epochs is the transition's Schedule().
// The history scan runs it on every block of a journal it reads.
func ValidateTransitionBlock(epochs []producerpolicy.Epoch, b *Block) error {
	return validateTransitionBlock(epochs, b)
}

// GuardSizes returns the sizes of the task replay-guard maps: the action IDs
// applied so far and the senders with a task nonce (task_guards.go hashes
// both). A nil store is an empty one.
func (s *TaskStateStore) GuardSizes() (actionIDs, senders int) {
	if s == nil {
		return 0, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.actionIDs), len(s.senderNonce)
}

// PooledSettlementSizes returns how many pooled Relay settlement proofs and
// receipts the store holds as consumed, and how many Relay bindings: the
// "pooled-proof:", "pooled-receipt:" and "relay:" entries of its state root.
func (s *TaskStateStore) PooledSettlementSizes() (proofs, receipts, relayBindings int) {
	if s == nil {
		return 0, 0, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.settledPooledProofs), len(s.settledPooledReceipts), len(s.pooledRelayBindings)
}

// GuardSize returns how many wallet recovery capsule action IDs the store
// holds (its replay-guard map). A nil store is an empty one.
func (s *RecoveryCapsuleStateStore) GuardSize() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.actionIDs)
}
