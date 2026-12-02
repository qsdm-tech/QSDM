package chain

// enrollment_admission.go: the producer-side admission adapter for
// signed qsdm/enroll/v2 transactions, the enrollment sibling of
// walletTransferSubmitter. It is wired only when the producer opens
// enrollment (cmd/qsdm, QSDM_HL2_ENROLLMENT_OPEN=1); block apply, replay and
// validation rules are unchanged.
//
// Under sealLifecycleMu (so the committed tip cannot move) it refuses:
//   - any contract but enrollment.SignedContractID;
//   - the producer's reserved tx ID prefixes, and any ID that already has a
//     receipt (a reused ID would replace receipt history by TxID);
//   - a tx that would fail at apply against the committed tip: a read-only
//     replay of EnrollmentApplier's validation (payload decode and fields,
//     ValidateEnrollAgainstState / ValidateUnenrollAgainstState, the exact
//     account nonce, and the balance for stake plus fee, with a missing
//     account allowed only for a zero-charge deferred-bond enroll at nonce 0).
//
// It then calls the mempool's Add, whose admission gate still verifies the
// ML-DSA signature and the stateless fields. The dry run is a filter, not a
// consensus rule: a tx it admits may still fail at apply (for example two
// pending enrolls for one GPU), which drops it with a failed receipt and
// leaves no state change, exactly as before.

import (
	"errors"
	"fmt"
	"strings"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// ErrEnrollmentAdmission wraps every refusal of the enrollment submitter that
// is not a duplicate (mempool.ErrDuplicateTx) or a full pool.
var ErrEnrollmentAdmission = errors.New("chain: enrollment admission refused")

type enrollmentSubmitter struct{ producer *BlockProducer }

// EnrollmentSubmitter returns an Add-compatible adapter (api.MempoolSubmitter)
// for the enroll and unenroll HTTP routes. The producer's applier must be an
// *EnrollmentAwareApplier with an enrollment applier wired, and
// SetAppendReceiptStore must be configured before it is served.
func (bp *BlockProducer) EnrollmentSubmitter() *enrollmentSubmitter {
	return &enrollmentSubmitter{producer: bp}
}

func (s *enrollmentSubmitter) Add(tx *mempool.Tx) error {
	if s == nil || s.producer == nil {
		return fmt.Errorf("%w: producer unavailable", ErrEnrollmentAdmission)
	}
	if tx == nil || tx.ID == "" {
		return fmt.Errorf("%w: transaction and ID are required", ErrEnrollmentAdmission)
	}
	if tx.ContractID != enrollment.SignedContractID {
		return fmt.Errorf("%w: contract_id must be %q", ErrEnrollmentAdmission, enrollment.SignedContractID)
	}
	for _, prefix := range reservedWalletTransferIDPrefixes {
		if strings.HasPrefix(tx.ID, prefix) {
			return fmt.Errorf("chain: enrollment ID uses reserved prefix %q: %w", prefix, mempool.ErrDuplicateTx)
		}
	}
	bp := s.producer
	bp.sealLifecycleMu.Lock()
	defer bp.sealLifecycleMu.Unlock()
	bp.mu.Lock()
	receipts, pool, applier := bp.appendReceipts, bp.pool, bp.applier
	bp.mu.Unlock()
	if receipts == nil || pool == nil {
		return fmt.Errorf("%w: receipt store and mempool are required", ErrEnrollmentAdmission)
	}
	if _, exists := receipts.Get(tx.ID); exists {
		return mempool.ErrDuplicateTx
	}
	aware, ok := applier.(*EnrollmentAwareApplier)
	if !ok || aware == nil || aware.EnrollmentApplier() == nil || aware.Accounts() == nil {
		return fmt.Errorf("%w: enrollment is not wired on this producer", ErrEnrollmentAdmission)
	}
	if err := CheckEnrollmentTxAgainstState(tx, aware.Accounts(), aware.EnrollmentApplier().State); err != nil {
		return fmt.Errorf("%w: %v", ErrEnrollmentAdmission, err)
	}
	return pool.Add(tx)
}

// CheckEnrollmentTxAgainstState is the read-only dry run of
// EnrollmentApplier.ApplyEnrollmentTx for a signed v2 tx: it returns the
// error the apply would return for a decode, field, state, nonce or balance
// failure, without mutating anything. It does not verify the signature (the
// mempool gate and the applier do).
func CheckEnrollmentTxAgainstState(tx *mempool.Tx, accounts *AccountStore, state enrollment.EnrollmentState) error {
	if tx == nil || accounts == nil || state == nil {
		return errors.New("nil tx, accounts or enrollment state")
	}
	if tx.ContractID != enrollment.SignedContractID {
		return fmt.Errorf("contract_id must be %q", enrollment.SignedContractID)
	}
	if tx.Fee < 0 {
		return errors.New("fee cannot be negative")
	}
	kind, err := enrollment.PeekKind(tx.Payload)
	if err != nil {
		return fmt.Errorf("peek enrollment kind: %w", err)
	}
	acc, haveAcc := accounts.Get(tx.Sender)
	switch kind {
	case enrollment.PayloadKindEnroll:
		p, err := enrollment.DecodeEnrollPayload(tx.Payload)
		if err != nil {
			return fmt.Errorf("decode enroll payload: %w", err)
		}
		if err := enrollment.ValidateEnrollFields(p, tx.Sender); err != nil {
			return fmt.Errorf("stateless enroll validation: %w", err)
		}
		deferred := p.BondMode == enrollment.BondModeMiningRewards
		if !haveAcc && !deferred {
			return fmt.Errorf("enroll sender %q has no account", tx.Sender)
		}
		var balanceDust uint64
		if haveAcc {
			balanceDust = balanceToDust(acc.Balance)
		}
		// AtAdmission: the producer refuses a case variant of an enrolled GPU at
		// once; the consensus rule binds from GPUUUIDFoldActivationHeight.
		if err := enrollment.ValidateEnrollAgainstStateAt(p, balanceDust, state, enrollment.AtAdmission); err != nil {
			return fmt.Errorf("stateful enroll validation: %w", err)
		}
		debit := dustToBalance(p.StakeDust) + tx.Fee
		if !haveAcc {
			// ChargeAndBumpNonceAllowCreate: only a zero charge at nonce 0.
			if debit != 0 || tx.Nonce != 0 {
				return fmt.Errorf("sender %s not found", tx.Sender)
			}
			return nil
		}
		return checkChargeAndBump(acc, debit, tx.Nonce)
	case enrollment.PayloadKindUnenroll:
		p, err := enrollment.DecodeUnenrollPayload(tx.Payload)
		if err != nil {
			return fmt.Errorf("decode unenroll payload: %w", err)
		}
		if err := enrollment.ValidateUnenrollFields(p, tx.Sender); err != nil {
			return fmt.Errorf("stateless unenroll validation: %w", err)
		}
		if err := enrollment.ValidateUnenrollAgainstState(p, tx.Sender, state); err != nil {
			return fmt.Errorf("stateful unenroll validation: %w", err)
		}
		if !haveAcc {
			return fmt.Errorf("sender %s not found", tx.Sender)
		}
		return checkChargeAndBump(acc, tx.Fee, tx.Nonce)
	default:
		return fmt.Errorf("unknown enrollment payload kind %q", kind)
	}
}

// checkChargeAndBump mirrors AccountStore.ChargeAndBumpNonce's checks on a
// copy of the account.
func checkChargeAndBump(acc *Account, amount float64, nonce uint64) error {
	if acc.Nonce != nonce {
		return fmt.Errorf("nonce mismatch for %s: expected %d, got %d", acc.Address, acc.Nonce, nonce)
	}
	if acc.Balance < amount {
		return fmt.Errorf("insufficient balance: have %.8f, need %.8f", acc.Balance, amount)
	}
	return nil
}
