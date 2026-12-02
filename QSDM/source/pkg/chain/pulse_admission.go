package chain

import (
	"encoding/hex"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/blackbeardONE/QSDM/internal/pulse"
)

// The producer's join policy (pulseAdmissionPrecheck) refuses these at the mempool. No block rule refuses them: a
// block that holds such a join is still valid, so full nodes need no change for it.
var (
	ErrPulseNotEnrolled   = errors.New("pulse: only the owner of an active miner enrollment can join a pool")
	ErrPulseAlreadyMember = errors.New("pulse: already a member of this pool")
)

// pulseAdmissionEnrolled reports whether an owner holds an active miner enrollment: the producer's live registry,
// installed by v2wiring.AttachToProducer. nil: joins are not checked against enrollments.
var pulseAdmissionEnrolled atomic.Pointer[func(owner string) bool]

// SetPulseAdmissionEnrollment installs the enrollment lookup the join policy uses. nil removes it.
func SetPulseAdmissionEnrollment(ownsActive func(owner string) bool) {
	if ownsActive == nil {
		pulseAdmissionEnrolled.Store(nil)
		return
	}
	pulseAdmissionEnrolled.Store(&ownsActive)
}

// pulseAdmissionState lets the stateless PulseAdmissionChecker refuse, at the
// mempool, PULSE txs that block production would refuse anyway: a settlement
// whose fee is above the pool's ceiling, a reclaim of an escrowed reward that is
// not yet due, and a leave from an owner in no pool. Without it such a tx answered
// 200 and only took a mempool slot until the next block refused it (found in the
// 2026-11-16 end-to-end test). The check is the same arithmetic as settle /
// reclaim; anything it cannot decide (an unknown escrow, a wrong signature) is left
// to block production. The join policy is the one deliberate exception: it refuses
// joins that a block would accept.
type pulseAdmissionState struct {
	store      *PulseStateStore
	nextHeight func() uint64
}

var pulseAdmission atomic.Pointer[pulseAdmissionState]

// SetPulseAdmissionState installs the live PULSE state and the height the next
// block will have (BlockProducer.TipHeight()+1). nil store or func removes it.
func SetPulseAdmissionState(store *PulseStateStore, nextHeight func() uint64) {
	if store == nil || nextHeight == nil {
		pulseAdmission.Store(nil)
		return
	}
	pulseAdmission.Store(&pulseAdmissionState{store: store, nextHeight: nextHeight})
}

// pulseAdmissionPrecheck returns an error when the tx is certain to be refused
// in the next block, and for the joins the producer's join policy does not take.
func pulseAdmissionPrecheck(sender string, a PulseAction) error {
	st := pulseAdmission.Load()
	if st == nil {
		return nil
	}
	switch a.Op {
	case "join":
		// The join policy: a join costs nothing and every node keeps every member for ever,
		// so joins from fresh keys could grow the PULSE state of every node without limit.
		//   - A pool member is an enrolled miner: it submits its own network proofs, and its rewards reach the
		//     pool's escrow through its enrollment. A join from an owner without an active enrollment is not taken.
		//   - A join to the pool the owner is already in would change nothing but the nonce.
		// A rejoin sent while the owner's leave is still in the mempool is refused as a duplicate; it can be sent
		// again once the leave is in a block.
		if p, ok := st.store.MemberPool(sender); ok && p == a.Pool {
			return ErrPulseAlreadyMember
		}
		if owns := pulseAdmissionEnrolled.Load(); owns != nil && !(*owns)(sender) {
			return ErrPulseNotEnrolled
		}
	case "leave":
		// A leave from an owner in no pool fails in every block. One sent while the owner's join is still in the
		// mempool is refused too; it can be sent again once the join is in a block.
		if _, ok := st.store.MemberPool(sender); !ok {
			return ErrPulseNotMember
		}
	case "settle":
		body, err := hex.DecodeString(a.Batch)
		if err != nil {
			return ErrPulseBadTx
		}
		b, err := pulse.DecodeBatch(body)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrPulseBadTx, err)
		}
		maxFee := PulseParamsSnapshot().MaxFeeBPS
		if e, ok := pulsePool(string(b.PoolID)); ok && e.MaxFeeBPS != 0 && e.MaxFeeBPS < maxFee {
			maxFee = e.MaxFeeBPS
		}
		if b.FeeBPS > maxFee {
			return fmt.Errorf("%w: fee %d bps above the ceiling %d", ErrPulseMismatch, b.FeeBPS, maxFee)
		}
	case "reclaim":
		h := st.nextHeight()
		after := PulseParamsSnapshot().ReclaimAfterBlocks
		st.store.mu.RLock()
		defer st.store.mu.RUnlock()
		for _, id := range a.Proofs {
			e, ok := st.store.escrow[id]
			if !ok || e.Owner != sender {
				continue // block production decides (it may be in flight)
			}
			if h < e.Height || h-e.Height < after {
				return ErrPulseNotDue
			}
		}
	}
	return nil
}
