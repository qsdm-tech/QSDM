package chain

import (
	"errors"
	"fmt"
	"math"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// The rc1120 follower transaction rules. Block replay verifies a
// transaction's authorization in the applier of its family: wallet transfers,
// PULSE, signed enrollment, streams, recovery capsules, QSDM-20 tokens, and
// task actions from a height each node configures. A plain ("") transfer, or a
// contract ID the applier does not route, goes to AccountStore.ApplyTx, which
// checks no signature. From the rc1120 rules height a block may carry only
// families whose authorization replay verifies.
//
// From the rc1120 rules height (rc1120_rules.go; zero: never) every node
// checks every transaction of every block, in production, external append and
// replay alike:
//
//	R0 the transaction belongs to a family a block may carry: the funder
//	   heartbeat (isFunderHeartbeat, sent by the funder), a mining reward from
//	   the funder, a wallet transfer, a task action, a PULSE transaction, a
//	   signed (v2) enrollment, a CELL stream action, a wallet recovery capsule,
//	   or a QSDM-20 token transaction in a block at or above the QSDM-20
//	   activation height (below it the token applier does not route the
//	   family). Every other plain transfer, the unsigned v1 enrollment, the
//	   slashing and governance families (unsigned by design and inert on the
//	   public network; enabling them again needs a signed format and a release)
//	   and every unknown contract ID are refused, as is a null transaction.
//	R3 a task action carries its Signature and PublicKey, whatever task-action
//	   signature height this node is configured with (a node without one
//	   replays unsigned task actions).
//	R4 Amount and Fee are finite and not negative; a task action's Fee is
//	   exactly zero, because the fee is not in the bytes its sender signs and
//	   replay charges it all the same.
//
// The R4 candidate clauses (txRuleCandidates) bind from the same height. They
// are kept apart because the history scan must confirm each of them first: a
// clause that an honest block breaks is removed from that list.
//
// The rules are stateless (the transaction and the block height decide them).
// A follower checks a whole block before the replay copy (CheckBlockTxRules,
// in TryAppendExternalBlock, which boot replay, HTTP sync, gossip and receipt
// regeneration share), and the producer drops an offending transaction with a
// TxFailed receipt before applying it (txRuleScope), so it never seals a block
// its followers refuse. With the issuance rule, a block moves a balance only
// with its owner's signature and mints only up to the schedule.
//
// The signatures themselves are verified by each family's applier on replay
// (the wallet envelope, the task action, PULSE, enrollment, stream,
// recovery and QSDM-20 payloads), never by the SignedTx digest
// (TxSigningHashV2): a
// SignedTx signature is dropped before its transaction reaches a block. The
// one family whose authority was that digest, the plain user transfer, is
// what R0 refuses.

// The names of the transaction rules: TxRuleError.Rule, the labels of the
// rc1120 shadow counts and of the history scan. Each R4 candidate clause has a
// name of its own (TxRuleCandidateClauses).
const (
	RC1120RuleFamily        = "tx_family"      // R0
	RC1120RuleTaskSignature = "task_signature" // R3
	RC1120RuleShape         = "tx_shape"       // R4
)

// ErrTxRule is returned for a transaction (or a block holding one) that breaks
// R0, R3, R4 or an R4 candidate clause. Every refusal is a *TxRuleError.
var ErrTxRule = errors.New("chain: transaction rule")

// TxRuleError names the rule, or the R4 candidate clause, that a transaction
// breaks. errors.Is(err, ErrTxRule) holds for it.
type TxRuleError struct {
	Rule   string // RC1120RuleFamily, RC1120RuleTaskSignature, RC1120RuleShape or a candidate clause
	TxID   string
	Reason string
}

func (e *TxRuleError) Error() string {
	return fmt.Sprintf("%v: %s: tx %q: %s", ErrTxRule, e.Rule, e.TxID, e.Reason)
}

func (e *TxRuleError) Unwrap() error { return ErrTxRule }

func refuseTx(rule string, tx *mempool.Tx, reason string) error {
	id := ""
	if tx != nil {
		id = tx.ID
	}
	return &TxRuleError{Rule: rule, TxID: id, Reason: reason}
}

// finiteNonNeg reports whether x is finite and not negative (-0 included,
// which every applier treats as zero). NaN and both infinities fail.
func finiteNonNeg(x float64) bool { return x >= 0 && x <= math.MaxFloat64 }

// checkTxRules applies R0, R3 and R4 to one transaction of a block at height;
// the caller checks that the rules are active there. The height decides only
// whether the QSDM-20 family is active. The candidate clauses are
// checkTxRuleCandidates.
func checkTxRules(tx *mempool.Tx, height uint64) error {
	if tx == nil {
		return refuseTx(RC1120RuleFamily, nil, "a null transaction")
	}
	if !finiteNonNeg(tx.Amount) || !finiteNonNeg(tx.Fee) {
		return refuseTx(RC1120RuleShape, tx,
			fmt.Sprintf("amount %v and fee %v must be finite and not negative", tx.Amount, tx.Fee))
	}
	switch tx.ContractID {
	case "":
		if tx.Sender != MiningRewardFunderAddress || !isFunderHeartbeat(tx) {
			return refuseTx(RC1120RuleFamily, tx,
				fmt.Sprintf("a plain transfer from %q: only the funder heartbeat may name no contract", tx.Sender))
		}
	case MiningRewardContractID:
		if tx.Sender != MiningRewardFunderAddress {
			return refuseTx(RC1120RuleFamily, tx, fmt.Sprintf("a mining reward sent by %q, not the funder", tx.Sender))
		}
	case WalletTransferContractID, PulseContractID, enrollment.SignedContractID,
		StreamContractID, RecoveryCapsuleContractID:
		// Each applier verifies the family's signature on replay.
	case QSDM20ContractID:
		// From the QSDM-20 activation height the token applier verifies the
		// sender's signature on replay (VerifyQSDM20Tx). Below it nothing
		// routes the family, so it is refused like an unknown contract.
		if !QSDM20ActiveAt(height) {
			return refuseTx(RC1120RuleFamily, tx,
				fmt.Sprintf("contract %q may not appear in a block below the QSDM-20 activation height", tx.ContractID))
		}
		// From the activation height a token transaction pays at least the
		// CELL transfer fee floor (QSDM20MinFeeDust).
		if err := checkQSDM20MinFee(tx.Fee); err != nil {
			return refuseTx(RC1120RuleShape, tx, err.Error())
		}
	case TaskContractID:
		if tx.Signature == "" || tx.PublicKey == "" {
			return refuseTx(RC1120RuleTaskSignature, tx, "a task action without its signature and public key")
		}
		if math.Float64bits(tx.Fee) != 0 {
			return refuseTx(RC1120RuleShape, tx,
				fmt.Sprintf("a task action with fee %v: the fee is not in the signed bytes", tx.Fee))
		}
	default:
		return refuseTx(RC1120RuleFamily, tx, fmt.Sprintf("contract %q may not appear in a block", tx.ContractID))
	}
	return nil
}

// txRuleCandidate is one R4 candidate clause: keeps reports whether tx keeps it.
type txRuleCandidate struct {
	name  string
	keeps func(tx *mempool.Tx) bool
	what  string
}

// txRuleCandidates are the R4 clauses held back for the history scan: the
// shape the first-party builders give a transaction (qsdmTaskActionMempoolTx,
// enrollment.SignedEnvelope.ToTransaction, the block driver; a QSDM-20 token
// transaction has gas limit 0 by its own rule), which no signature covers. They bind from the rc1120 rules height
// like R0-R4. The scan, and after the release shadow mode, count each clause
// on its own; a clause that any honest block breaks is removed from this list,
// never relaxed.
var txRuleCandidates = []txRuleCandidate{
	{"candidate_task_recipient", func(tx *mempool.Tx) bool {
		return tx.ContractID != TaskContractID || tx.Recipient == ""
	}, "a task action names no recipient"},
	{"candidate_task_gas", func(tx *mempool.Tx) bool {
		return tx.ContractID != TaskContractID || tx.GasLimit == 0
	}, "a task action has gas limit 0"},
	{"candidate_enroll_recipient", func(tx *mempool.Tx) bool {
		return tx.ContractID != enrollment.SignedContractID || tx.Recipient == ""
	}, "a signed enrollment names no recipient"},
	{"candidate_enroll_amount", func(tx *mempool.Tx) bool {
		return tx.ContractID != enrollment.SignedContractID || math.Float64bits(tx.Amount) == 0
	}, "a signed enrollment has amount 0"},
	{"candidate_gas", func(tx *mempool.Tx) bool {
		return tx.GasLimit == 0
	}, "every transaction has gas limit 0"},
}

// TxRuleCandidateClauses returns the names of the R4 candidate clauses in
// force, in the order they are checked.
func TxRuleCandidateClauses() []string {
	out := make([]string, len(txRuleCandidates))
	for i, c := range txRuleCandidates {
		out[i] = c.name
	}
	return out
}

// checkTxRuleCandidates applies the R4 candidate clauses to one transaction
// (the caller checks the height) and returns the first one it breaks. A null
// transaction is R0's to refuse.
func checkTxRuleCandidates(tx *mempool.Tx) error {
	if tx == nil {
		return nil
	}
	for _, c := range txRuleCandidates {
		if !c.keeps(tx) {
			return refuseTx(c.name, tx, "R4 candidate: "+c.what)
		}
	}
	return nil
}

// checkTxRulesAll is R0, R3, R4 and then the R4 candidate clauses, for a
// transaction of a block at height.
func checkTxRulesAll(tx *mempool.Tx, height uint64) error {
	if err := checkTxRules(tx, height); err != nil {
		return err
	}
	return checkTxRuleCandidates(tx)
}

// CheckBlockTxRules applies R0, R3, R4 and the R4 candidate clauses to every
// transaction of a block (nil below the rc1120 rules height). Any failure
// refuses the block.
func CheckBlockTxRules(blk *Block) error {
	if blk == nil {
		return errors.New("chain: nil block")
	}
	if !RC1120RulesActiveAt(blk.Height) {
		return nil
	}
	for i, tx := range blk.Transactions {
		if err := checkTxRulesAll(tx, blk.Height); err != nil {
			return fmt.Errorf("block %d tx %d: %w", blk.Height, i, err)
		}
	}
	return nil
}

// txRuleScope is the producer's side of the rules: ProduceBlock checks each
// drained transaction before applying it and drops one the rules refuse with a
// TxFailed receipt, so it never seals a block its followers refuse. Inert
// below the rc1120 rules height.
type txRuleScope struct {
	active bool
	height uint64
}

func newTxRuleScope(height uint64) txRuleScope {
	return txRuleScope{active: RC1120RulesActiveAt(height), height: height}
}

// check reports whether tx may join the block. It changes nothing.
func (s txRuleScope) check(tx *mempool.Tx) error {
	if !s.active {
		return nil
	}
	return checkTxRulesAll(tx, s.height)
}
