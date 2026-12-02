package chain

// The replay-guard segment (task_guards.go) where it meets the public tree's
// QSDM-20 token state and PULSE: it folds last, after the QSDM-20, PULSE and
// enrollment segments, so every root below the rc1120 rules height is the
// root it was, tokens and PULSE state included.

import (
	"testing"
)

func TestTaskGuards_FoldLastAfterQSDM20AndPulse(t *testing.T) {
	setQSDM20ActivationForTest(t, 1)
	f := newPulseFix(t, activeParams())
	tokens := NewQSDM20StateStore()
	f.aware.SetQSDM20StateStore(tokens)
	f.aware.SetTaskStateStore(NewTaskStateStore())
	f.aware.SetRecoveryCapsuleStateStore(NewRecoveryCapsuleStateStore())
	f.must(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: string(f.pool.ID())}))
	issuer := newQSDM20Wallet(t)
	f.accounts.Credit(issuer.address, 1)
	if err := f.aware.ApplyTx(issuer.signedTx(t, 0, QSDM20MinFeeDust, qsdm20Create("GRD", "Guard fold", 0, "1", "1", QSDM20MintNone, ""))); err != nil {
		t.Fatal(err)
	}
	if tokens.Count() == 0 || f.ps.Count() == 0 {
		t.Fatalf("fixture: %d tokens, %d PULSE entries", tokens.Count(), f.ps.Count())
	}

	// The public root with tokens and PULSE state: base -> qsdm-20 -> pulse.
	withTokens := NewEnrollmentAwareApplier(f.accounts, NewEnrollmentApplier(f.accounts, f.state))
	withTokens.SetQSDM20StateStore(tokens)
	public := pulseRoot(withTokens.StateRoot(), f.ps.StateRoot())

	const h = 100
	setRC1120ForTest(t, h)
	f.aware.SetStateRootHeight(h - 1)
	below := f.aware.StateRoot()
	if below != public {
		t.Fatalf("below the rc1120 height the root changed: %s, want the public root %s", below, public)
	}
	f.aware.SetStateRootHeight(h)
	at := f.aware.StateRoot()
	want := foldReplayGuards(public, f.aware.TaskStateStore(), f.aware.RecoveryCapsuleStateStore())
	if at == public || at != want {
		t.Fatalf("at the rc1120 height: root %s, want the public root %s with the guards folded last: %s", at, public, want)
	}
}
