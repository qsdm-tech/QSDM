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
// is undone, so the enrollment state is as it was before the transaction. It
// never splits the reward; ApplyMiningRewardTxAt does from the network-rewards
// activation height.
func (a *EnrollmentApplier) ApplyMiningRewardTx(tx *mempool.Tx) error {
	_, err := a.applyMiningReward(tx, 0, false)
	return err
}

// ApplyMiningRewardTxAt is ApplyMiningRewardTx for a reward in the block at
// height. From the network-rewards activation height (network_rewards.go) the
// reward is split: the funder is debited the whole reward as before, the
// Operations, Play Rewards and Security funds are credited their shares, and
// the miner's share alone fills deferred bonds and is credited. Below the
// height it is exactly ApplyMiningRewardTx.
func (a *EnrollmentApplier) ApplyMiningRewardTxAt(tx *mempool.Tx, height uint64) error {
	_, err := a.applyMiningReward(tx, height, true)
	return err
}

// ApplyMiningRewardTxAtCredited is ApplyMiningRewardTxAt that also returns the
// amount actually credited to tx.Recipient (the whole reward less the funds'
// shares and any bond it locked). A PULSE escrow records exactly this amount:
// from the network-rewards height the escrow account receives the miner's share,
// not the whole reward, and a settlement may move only what it holds.
func (a *EnrollmentApplier) ApplyMiningRewardTxAtCredited(tx *mempool.Tx, height uint64) (float64, error) {
	return a.applyMiningReward(tx, height, true)
}

func (a *EnrollmentApplier) applyMiningReward(tx *mempool.Tx, height uint64, atHeight bool) (float64, error) {
	if a == nil || a.Accounts == nil || a.State == nil {
		return 0, errors.New("chain: mining reward enrollment state is not wired")
	}
	if tx == nil {
		return 0, errors.New("chain: nil mining reward tx")
	}
	if tx.ContractID != MiningRewardContractID || tx.Sender != MiningRewardFunderAddress {
		return 0, fmt.Errorf("chain: invalid mining reward contract or sender")
	}
	if tx.Fee != 0 || tx.Amount <= 0 || tx.Recipient == "" {
		return 0, fmt.Errorf("chain: invalid mining reward shape")
	}

	cloneable, ok := a.State.(enrollment.CloneableState)
	if !ok {
		return 0, errors.New("chain: mining reward requires cloneable enrollment state")
	}
	rewardDust := balanceToDust(tx.Amount)
	// A PULSE escrow reward belongs to its member: any deferred bond is the
	// member's, and a pooled reward must never fill one (the escrow account
	// would then hold less than the proofs it records), so the producer pools
	// only members without an outstanding bond and this refuses otherwise.
	// The same holds on the network-rewards path below.
	bondOwner := tx.Recipient
	_, member, escrow := ParsePulseEscrow(tx.Recipient)
	if escrow {
		bondOwner = member
	}
	if atHeight && NetworkRewardsActiveAt(height) {
		return a.applySplitReward(tx, height, cloneable, bondOwner, escrow)
	}
	lockedDust, undo := accrueBondUndoable(a.State, cloneable, bondOwner, rewardDust)
	if lockedDust > rewardDust {
		_ = undo()
		return 0, errors.New("chain: enrollment locked more than the protocol reward")
	}
	if escrow && lockedDust > 0 {
		_ = undo()
		return 0, ErrPulseBondLocked
	}
	liquidAmount := tx.Amount - dustToBalance(lockedDust)
	if liquidAmount < 0 {
		liquidAmount = 0
	}
	if err := a.Accounts.ApplyProtocolReward(tx, liquidAmount); err != nil {
		if restoreErr := undo(); restoreErr != nil {
			return 0, fmt.Errorf("chain: apply mining reward: %v (enrollment rollback failed: %w)", err, restoreErr)
		}
		return 0, fmt.Errorf("chain: apply mining reward: %w", err)
	}
	return liquidAmount, nil
}

// accrueBondUndoable fills bondOwner's deferred bonds from dust
// (AccrueBondFromReward) and returns the undo of exactly that, for the reward's
// failure returns. rc1120 T2: a reward used to copy the whole registry first
// (a deep copy of every record per reward, and each block's rewards apply
// twice: the speculative replay and the live apply) only to put it back on a
// failure. The accrual writes nothing but the StakeDust of the records it
// fills, and the account step that may fail after it changes no enrollment
// state, so enrollment.InMemoryState records those values and the undo
// restores them: the same state, error and root as the copy
// (mining_reward_undo_test.go runs both). A cloneable state without that is
// copied as before.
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

// applySplitReward is the network-rewards path of applyMiningReward. The
// Security fund's balance is read when this reward is applied, so the
// ceiling is decided in block order, the same on every node. bondOwner and
// escrow are the PULSE view of the recipient (applyMiningReward): a deferred
// bond fills from the miner's share of its owner, never from a pooled reward.
func (a *EnrollmentApplier) applySplitReward(tx *mempool.Tx, height uint64,
	cloneable enrollment.CloneableState, bondOwner string, escrow bool) (float64, error) {
	cfg, _ := NetworkRewards()
	var securityDust uint64
	if acc, ok := a.Accounts.Get(cfg.SecurityFund); ok && acc != nil {
		securityDust = balanceToDust(acc.Balance)
	}
	split, cfg, _ := rewardSplitFor(height, rewardDustOf(tx.Amount), securityDust)
	lockedDust, undo := accrueBondUndoable(a.State, cloneable, bondOwner, split.Miner)
	if lockedDust > split.Miner {
		_ = undo()
		return 0, errors.New("chain: enrollment locked more than the miner's share of the protocol reward")
	}
	if escrow && lockedDust > 0 {
		_ = undo()
		return 0, ErrPulseBondLocked
	}
	held := split.Ops + split.Play + split.Security + lockedDust
	credits := []ProtocolCredit{
		{Address: cfg.OpsFund, Amount: dustToBalance(split.Ops)},
		{Address: cfg.PlayFund, Amount: dustToBalance(split.Play)},
		{Address: cfg.SecurityFund, Amount: dustToBalance(split.Security)},
	}
	if escrow && split.SecurityToMiner > 0 {
		// Rule 3 for a pooled reward: the Security share given back to the
		// miner goes to the member's own account, not the escrow, so the
		// escrow account receives the same amount whatever the Security fund
		// holds (pulseEscrowRewardCell) and the boot replay of stored blocks,
		// which cannot see that balance, records what it received.
		held += split.SecurityToMiner
		credits = append(credits, ProtocolCredit{Address: bondOwner, Amount: dustToBalance(split.SecurityToMiner)})
	}
	liquidAmount := tx.Amount - dustToBalance(held)
	if liquidAmount < 0 {
		liquidAmount = 0
	}
	if err := a.Accounts.ApplyProtocolRewardSplit(tx, liquidAmount, credits); err != nil {
		if restoreErr := undo(); restoreErr != nil {
			return 0, fmt.Errorf("chain: apply mining reward: %v (enrollment rollback failed: %w)", err, restoreErr)
		}
		return 0, fmt.Errorf("chain: apply mining reward: %w", err)
	}
	return liquidAmount, nil
}

// pulseEscrowRewardCell is what a reward of amount in the block at height
// credits a PULSE escrow account (applyMiningReward): the whole reward below
// the network-rewards height, from it the reward less the Operations, Play
// Rewards and Security shares (an escrow reward that would fill a deferred
// bond is refused, so no bond is taken), whatever the Security fund holds: at
// its ceiling the Security share given back to the miner goes to the member's
// own account (applySplitReward). The block alone decides it, so the boot
// replay of stored blocks (PulseStateStore.RecordEscrowFromBlock) records what
// the applier recorded. It is the same float arithmetic as applySplitReward's.
func pulseEscrowRewardCell(height uint64, amount float64) float64 {
	if !NetworkRewardsActiveAt(height) {
		return amount
	}
	s := SplitRewardDust(rewardDustOf(amount), false)
	if c := amount - dustToBalance(s.Ops+s.Play+s.Security); c > 0 {
		return c
	}
	return 0
}
