package chain

import (
	"errors"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// The token fee floor is the CELL transfer floor (the gossip MinFee default),
// 100 dust, not a number of its own.
func TestQSDM20MinFeeIsTheTransferFloor(t *testing.T) {
	if DefaultGossipValidationConfig().MinFee != TransferMinFeeCell {
		t.Fatalf("gossip MinFee %v is not TransferMinFeeCell %v", DefaultGossipValidationConfig().MinFee, TransferMinFeeCell)
	}
	d, err := CellToDust(TransferMinFeeCell)
	if err != nil || d != QSDM20MinFeeDust || QSDM20MinFeeDust != 100 {
		t.Fatalf("QSDM20MinFeeDust = %d, CellToDust(TransferMinFeeCell) = %d (%v), want 100", QSDM20MinFeeDust, d, err)
	}
}

// From the activation height a token transaction below the floor is refused
// by admission, by the block transaction rules and by the applier (live and
// historical replay); at the floor it passes all of them.
func TestQSDM20FeeFloorFromActivation(t *testing.T) {
	setRC1120ForTest(t, 1)
	r := newQSDM20Rig(t, 50)
	w := r.wallet(5)
	create := qsdm20Create("FEE", "Fee floor", 0, "1", "1", QSDM20MintNone, "")
	below := r.tx(w, QSDM20MinFeeDust-1, create)
	zero := r.tx(w, 0, create)
	at := r.tx(w, QSDM20MinFeeDust, create)

	admit := QSDM20AdmissionChecker(r.aware.NextBlockHeight, func(*mempool.Tx) error { return nil })
	for name, tx := range map[string]*mempool.Tx{"zero": zero, "one below": below} {
		if err := admit(tx); !errors.Is(err, ErrQSDM20FeeBelowFloor) {
			t.Fatalf("admission, %s: %v", name, err)
		}
		if err := r.aware.CheckQSDM20Tx(tx); !errors.Is(err, ErrQSDM20FeeBelowFloor) {
			t.Fatalf("API check, %s: %v", name, err)
		}
		if err := CheckBlockTxRules(blockOf(50, tx)); txRuleOf(err) != RC1120RuleShape ||
			!strings.Contains(err.Error(), "below the transfer fee floor") {
			t.Fatalf("block rule, %s: %v", name, err)
		}
		if err := NewQSDM20StateStore().ApplyHistoricalTx(tx, 50); !errors.Is(err, ErrQSDM20FeeBelowFloor) {
			t.Fatalf("historical replay, %s: %v", name, err)
		}
		r.refused(tx, ErrQSDM20FeeBelowFloor)
	}
	if err := admit(at); err != nil {
		t.Fatalf("admission at the floor: %v", err)
	}
	if err := CheckBlockTxRules(blockOf(50, at)); err != nil {
		t.Fatalf("block rule at the floor: %v", err)
	}
	r.mustApply(at)
	if acc, _ := r.accounts.Get(w.address); acc.Nonce != 1 || acc.Balance != 5-DustToCell(QSDM20MinFeeDust) {
		t.Fatalf("fee and nonce after a floor fee: %+v", acc)
	}
}

// Below the activation height the floor changes nothing: a zero-fee token
// transaction is refused by the block rules as before (as a contract nothing
// routes, rule tx_family), and admission refuses it as inactive.
func TestQSDM20FeeFloorChangesNothingBelowActivation(t *testing.T) {
	setRC1120ForTest(t, txRulesH)
	const qsdm20At = txRulesH + 10
	setQSDM20ActivationForTest(t, qsdm20At)
	w := newQSDM20Wallet(t)
	tx := w.signedTx(t, 0, 0, qsdm20Create("OLD", "Below", 0, "1", "1", QSDM20MintNone, ""))
	if err := CheckBlockTxRules(blockOf(qsdm20At-1, tx)); txRuleOf(err) != RC1120RuleFamily {
		t.Fatalf("below the height: got %v, want rule %q", err, RC1120RuleFamily)
	}
	admit := QSDM20AdmissionChecker(func() (uint64, bool) { return qsdm20At - 1, true }, nil)
	if err := admit(tx); !errors.Is(err, ErrQSDM20Inactive) {
		t.Fatalf("admission below the height: %v", err)
	}
}
