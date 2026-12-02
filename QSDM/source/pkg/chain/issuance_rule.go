package chain

import (
	"errors"
	"fmt"
	"math"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// The issuance rule. Mining rewards are paid from the synthetic
// qsdm-system-funder account, so the funder's outflow is the only way new
// CELL reaches anyone. The producer bounds that outflow (the schedule, the
// per-block sum I3, the budget and the per-owner cap: PayoutLedger.PreSeal
// and the H8 audit of local seals); this rule makes the per-block bound part
// of block validity, checked by every node.
//
// From the rc1120 rules height (rc1120_rules.go; zero: never) every node
// checks two things on every block, in production, external append and replay
// alike:
//
//	R1 every transaction sent by the funder is either the heartbeat (no
//	   contract, the funder to itself, amount 0, fee 0) or a mining reward
//	   (MiningRewardContractID, fee 0, a positive finite amount, a recipient
//	   other than the funder). Nothing else may debit the funder: a plain or
//	   unknown-contract transfer from it is refused.
//	R2 the float sum of the block's funder amounts, in block order, is at most
//	   ScheduledRewardCell(height) * (1 + IssuanceSumSlack): the reward the
//	   schedule pays at that height (EmissionSchedule.RewardDustAt, so 4.56
//	   CELL from the network-rewards height), with the producer's own slack
//	   for the float split of one reward over several miners (PreSeal I3). A
//	   reward's gross amount counts, whatever part of it fills a deferred
//	   bond, goes to a PULSE escrow or goes to the three network funds.
//
// The rule is stateless (the block and its height decide it), so it runs
// before the expensive replay copy. Every honest block passes it: the
// producer's PreSeal refuses a reward set above the same bound, and builds no
// other funder transaction than the heartbeat.
//
// Not covered (documented, out of this rule): the per-owner epoch cap (a
// producer setting, Genesis Policy v1.2 clause 9.3), double payment of a proof
// (the producer's ledger), and a cumulative counter in the state root
// (consensus-native issuance). Per-block R2 at every height from the activation
// already keeps cumulative issuance within the schedule, and so within the cap.

// IssuanceSumSlack is the relative float slack of R2, the producer's
// legacymining.RewardSumSlack (2^-40): a reward split over several miners in
// float can sum one ULP above the scheduled reward (live blocks 41 and 300,000
// do).
const IssuanceSumSlack = 1.0 / (1 << 40)

// ErrIssuanceRule is returned for a block (or, in production, a transaction)
// that breaks R1 or R2.
var ErrIssuanceRule = errors.New("chain: issuance rule")

// IssuanceRuleActiveAt reports whether the rule binds a block at height h: it
// is one of the rc1120 rules and has no height of its own
// (SetRC1120RulesHeight).
func IssuanceRuleActiveAt(h uint64) bool { return RC1120RulesActiveAt(h) }

// ScheduledRewardCell is the reward the schedule pays at height, in float
// CELL, exactly as the producer computes it (blockdriver rewardCellForHeight,
// legacymining.DefaultRewardCell).
func ScheduledRewardCell(height uint64) float64 {
	return float64(DefaultEmissionSchedule().RewardDustAt(height)) / float64(DustPerCell)
}

// isFunderHeartbeat is the driver's heartbeat shape.
func isFunderHeartbeat(tx *mempool.Tx) bool {
	return tx.ContractID == "" && tx.Recipient == MiningRewardFunderAddress &&
		math.Float64bits(tx.Amount) == 0 && math.Float64bits(tx.Fee) == 0
}

// checkFunderTxShape is R1 for one funder transaction.
func checkFunderTxShape(tx *mempool.Tx) error {
	if isFunderHeartbeat(tx) {
		return nil
	}
	if tx.ContractID != MiningRewardContractID {
		return fmt.Errorf("%w: tx %s: the funder may send only the heartbeat and mining rewards, not contract %q amount %v",
			ErrIssuanceRule, tx.ID, tx.ContractID, tx.Amount)
	}
	if math.Float64bits(tx.Fee) != 0 || !(tx.Amount > 0) || math.IsInf(tx.Amount, 0) ||
		tx.Recipient == "" || tx.Recipient == MiningRewardFunderAddress {
		return fmt.Errorf("%w: tx %s: malformed mining reward (amount %v fee %v recipient %q)",
			ErrIssuanceRule, tx.ID, tx.Amount, tx.Fee, tx.Recipient)
	}
	return nil
}

// issuanceScope applies the rule to one block, transaction by transaction,
// in block order: the producer checks each drained transaction before it
// applies it, and a follower checks a whole block (CheckBlockIssuance). Both
// add the same amounts in the same order, so they reach the same verdict.
type issuanceScope struct {
	active bool
	height uint64
	limit  float64
	sum    float64
}

func newIssuanceScope(height uint64) *issuanceScope {
	if !IssuanceRuleActiveAt(height) {
		return &issuanceScope{}
	}
	return issuanceScopeAt(height)
}

// issuanceScopeAt is the rule's scope at height whatever the activation height
// (shadow mode and the history scan evaluate the rule as if it were active).
func issuanceScopeAt(height uint64) *issuanceScope {
	return &issuanceScope{active: true, height: height,
		limit: ScheduledRewardCell(height) * (1 + IssuanceSumSlack)}
}

// check reports whether tx may join the block after the transactions included
// so far. It changes nothing.
func (s *issuanceScope) check(tx *mempool.Tx) error {
	if s == nil || !s.active || tx == nil || tx.Sender != MiningRewardFunderAddress {
		return nil
	}
	if err := checkFunderTxShape(tx); err != nil {
		return err
	}
	if sum := s.sum + tx.Amount; !(sum <= s.limit) {
		return fmt.Errorf("%w: funder amounts sum to %v at height %d, above the scheduled reward %v",
			ErrIssuanceRule, sum, s.height, ScheduledRewardCell(s.height))
	}
	return nil
}

// include records that tx is part of the block.
func (s *issuanceScope) include(tx *mempool.Tx) {
	if s == nil || !s.active || tx == nil || tx.Sender != MiningRewardFunderAddress {
		return
	}
	s.sum += tx.Amount
}

// CheckBlockIssuance applies R1 and R2 to a whole block (nil below the
// activation height). Any failure refuses the block.
func CheckBlockIssuance(blk *Block) error {
	if blk == nil {
		return errors.New("chain: nil block")
	}
	s := newIssuanceScope(blk.Height)
	if !s.active {
		return nil
	}
	return checkBlockIssuanceIn(blk, s)
}

// checkBlockIssuanceIn applies an active scope to a whole block.
func checkBlockIssuanceIn(blk *Block, s *issuanceScope) error {
	for i, tx := range blk.Transactions {
		if err := s.check(tx); err != nil {
			return fmt.Errorf("block %d tx %d: %w", blk.Height, i, err)
		}
		s.include(tx)
	}
	return nil
}
