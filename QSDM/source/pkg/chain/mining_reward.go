package chain

import (
	"errors"
	"fmt"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// MiningRewardContractID marks validator-created protocol reward transfers so
// every validator can apply deferred-bond withholding during block replay.
const MiningRewardContractID = "qsdm/mining-reward/v1"

// MiningRewardFunderAddress is the protocol account debited by mining rewards.
const MiningRewardFunderAddress = "qsdm-system-funder"

// ApplyMiningRewardTx atomically coordinates the account transfer with the
// enrollment bond accrual. If the reward fails after the accrual, the accrual
// is undone, so the enrollment state is as it was before the transaction.
func (a *EnrollmentApplier) ApplyMiningRewardTx(tx *mempool.Tx) error {
	if a == nil || a.Accounts == nil || a.State == nil {
		return errors.New("chain: mining reward enrollment state is not wired")
	}
	if tx == nil {
		return errors.New("chain: nil mining reward tx")
	}
	if tx.ContractID != MiningRewardContractID || tx.Sender != MiningRewardFunderAddress {
		return fmt.Errorf("chain: invalid mining reward contract or sender")
	}
	if tx.Fee != 0 || tx.Amount <= 0 || tx.Recipient == "" {
		return fmt.Errorf("chain: invalid mining reward shape")
	}

	cloneable, ok := a.State.(enrollment.CloneableState)
	if !ok {
		return errors.New("chain: mining reward requires cloneable enrollment state")
	}
	rewardDust := balanceToDust(tx.Amount)
	// A PULSE escrow reward belongs to its member: any deferred bond is the
	// member's, and a pooled reward must never fill one (the escrow account
	// would then hold less than the proofs it records), so the producer pools
	// only members without an outstanding bond and this refuses otherwise.
	bondOwner := tx.Recipient
	_, member, escrow := ParsePulseEscrow(tx.Recipient)
	if escrow {
		bondOwner = member
	}
	lockedDust, undo := accrueBondUndoable(a.State, cloneable, bondOwner, rewardDust)
	if lockedDust > rewardDust {
		_ = undo()
		return errors.New("chain: enrollment locked more than the protocol reward")
	}
	if escrow && lockedDust > 0 {
		_ = undo()
		return ErrPulseBondLocked
	}
	liquidAmount := tx.Amount - dustToBalance(lockedDust)
	if liquidAmount < 0 {
		liquidAmount = 0
	}
	if err := a.Accounts.ApplyProtocolReward(tx, liquidAmount); err != nil {
		if restoreErr := undo(); restoreErr != nil {
			return fmt.Errorf("chain: apply mining reward: %v (enrollment rollback failed: %w)", err, restoreErr)
		}
		return fmt.Errorf("chain: apply mining reward: %w", err)
	}
	return nil
}

// accrueBondUndoable fills bondOwner's deferred bonds from dust
// (AccrueBondFromReward) and returns the undo of exactly that, for the reward's
// failure returns. A reward used to copy the whole registry first (a deep copy
// of every record per reward, and each block's rewards apply twice: the
// speculative replay and the live apply) only to put it back on a failure.
// The accrual writes nothing but the StakeDust of the records it fills, and
// the account step that may fail after it changes no enrollment state, so
// enrollment.InMemoryState records those values and the undo restores them:
// the same state, error and root as the copy (mining_reward_undo_test.go runs
// both). A cloneable state without that is copied as before.
func accrueBondUndoable(state EnrollmentStateMutator, cloneable enrollment.CloneableState, bondOwner string, dust uint64) (uint64, func() error) {
	if u, ok := state.(interface {
		AccrueBondFromRewardUndoable(string, uint64) (uint64, enrollment.BondAccrualUndo)
	}); ok {
		locked, undo := u.AccrueBondFromRewardUndoable(bondOwner, dust)
		return locked, func() error { undo.Undo(); return nil }
	}
	before := cloneable.Clone()
	return state.AccrueBondFromReward(bondOwner, dust), func() error { return cloneable.Restore(before) }
}
