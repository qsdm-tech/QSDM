package chain

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/pulse"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// PULSE and the network-rewards split together (rc1119): from the network-rewards
// height a pooled reward is split like any other, the member's escrow account
// receives the miner's share only, and the escrow records exactly that, so a
// settlement or reclaim moves what the escrow account holds. (Recording the whole
// reward made every settlement and reclaim fail for want of funds.)

func pulseNRFix(t *testing.T, nrHeight uint64) (*pulseFix, string, string, string) {
	t.Helper()
	setNetworkRewardsForTest(t, nrHeight)
	f := newPulseFix(t, activeParams())
	pool := string(f.pool.ID())
	m1, m2 := string(f.m1.ID()), string(f.m2.ID())
	f.must(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool}))
	f.must(f.pulseTx(f.m2, PulseAction{Op: "join", Pool: pool}))
	return f, pool, m1, m2
}

func TestPulseNetworkRewards_EscrowGetsTheMinerShareAndSettles(t *testing.T) {
	f, pool, m1, m2 := pulseNRFix(t, 15) // the fixture's height is 20: the split is on
	esc := PulseEscrowAddress(pool, m1)
	f.rewardOK(esc, 4, "p1", "p2")
	if !near(f.bal(esc), 3.4) || !near(f.bal(nrOps), 0.32) || !near(f.bal(nrPlay), 0.2) || !near(f.bal(nrSecurity), 0.08) {
		t.Fatalf("escrow %.8f ops %.8f play %.8f security %.8f", f.bal(esc), f.bal(nrOps), f.bal(nrPlay), f.bal(nrSecurity))
	}
	body, sig := f.batch(1, 100, []string{proofHex("p1"), proofHex("p2")},
		[]pulse.Weight{{Owner: f.m1.ID(), Weight: 1}, {Owner: f.m2.ID(), Weight: 3}})
	if err := f.apply(f.pulseTx(f.pool, PulseAction{Op: "settle", Batch: body, BatchSig: sig})); err != nil {
		t.Fatalf("settlement after the split: %v", err)
	}
	// 3.4 CELL pooled: 1 % fee = 0.034; 3.366 split 1:3.
	if !near(f.bal(m1), 0.8415) || !near(f.bal(m2), 2.5245) || !near(f.bal(f.fee), 0.034) {
		t.Fatalf("m1 %.8f m2 %.8f fee %.8f", f.bal(m1), f.bal(m2), f.bal(f.fee))
	}
	if f.bal(esc) > 1e-9 || f.bal(pulseCarry(pool)) > 1e-9 || f.bal(esc) < -1e-12 {
		t.Fatalf("escrow %v carry %v left", f.bal(esc), f.bal(pulseCarry(pool)))
	}
}

func TestPulseNetworkRewards_ReclaimMovesTheMinerShare(t *testing.T) {
	f, pool, m1, _ := pulseNRFix(t, 15)
	esc := PulseEscrowAddress(pool, m1)
	f.rewardOK(esc, 2, "r1")
	f.height += 100
	if err := f.apply(f.pulseTx(f.m1, PulseAction{Op: "reclaim", Proofs: []string{proofHex("r1")}})); err != nil {
		t.Fatalf("reclaim after the split: %v", err)
	}
	if !near(f.bal(m1), 1.7) || f.bal(esc) > 1e-9 || f.bal(esc) < -1e-12 {
		t.Fatalf("reclaim paid %.8f, escrow left %v", f.bal(m1), f.bal(esc))
	}
}

func TestPulseNetworkRewards_ManyRewardsSettleExactly(t *testing.T) {
	f, pool, m1, _ := pulseNRFix(t, 15)
	esc := PulseEscrowAddress(pool, m1)
	var ids []string
	for i, amt := range []float64{4.56, 3.876, 0.1, 1.23456789, 2.00000001} {
		id := string(rune('a' + i))
		ids = append(ids, proofHex(id))
		f.rewardOK(esc, amt, id)
	}
	body, sig := f.batch(1, 0, ids, []pulse.Weight{{Owner: f.m1.ID(), Weight: 1}})
	if err := f.apply(f.pulseTx(f.pool, PulseAction{Op: "settle", Batch: body, BatchSig: sig})); err != nil {
		t.Fatalf("settling five split rewards: %v", err)
	}
	// Each escrow record is the floor of what the escrow account received (never
	// more than it holds, so a settlement never fails for want of funds); at most
	// one dust per reward stays behind, as sub-dust remainders do without the split.
	if f.bal(esc) > 5e-8+1e-12 || f.bal(esc) < -1e-12 {
		t.Fatalf("escrow left %.10f (more than one dust per reward)", f.bal(esc))
	}
}

func TestPulseNetworkRewards_BelowTheHeightIsTheWholeReward(t *testing.T) {
	f, pool, m1, _ := pulseNRFix(t, 25) // the fixture's height is 20: the split is not on yet
	esc := PulseEscrowAddress(pool, m1)
	f.rewardOK(esc, 3, "w1")
	if !near(f.bal(esc), 3) || f.bal(nrOps) != 0 {
		t.Fatalf("below the height: escrow %.8f ops %.8f", f.bal(esc), f.bal(nrOps))
	}
	body, sig := f.batch(1, 0, []string{proofHex("w1")}, []pulse.Weight{{Owner: f.m1.ID(), Weight: 1}})
	if err := f.apply(f.pulseTx(f.pool, PulseAction{Op: "settle", Batch: body, BatchSig: sig})); err != nil {
		t.Fatalf("settlement below the height: %v", err)
	}
	if !near(f.bal(m1), 3) || f.bal(esc) > 1e-9 {
		t.Fatalf("m1 %.8f escrow %v", f.bal(m1), f.bal(esc))
	}
}

func TestPulseNetworkRewards_EscrowStillRefusesADeferredBond(t *testing.T) {
	setNetworkRewardsForTest(t, 15)
	f := newPulseFix(t, activeParams())
	pool := string(f.pool.ID())
	m1 := string(f.m1.ID())
	if err := f.state.ApplyEnroll(enrollment.EnrollmentRecord{NodeID: "rig", Owner: m1, GPUUUID: "GPU-p",
		BondMode: enrollment.BondModeMiningRewards, RequiredStakeDust: mining.MinEnrollStakeDust}); err != nil {
		t.Fatal(err)
	}
	f.height = enrollment.DeferredBondActivationHeight + 20
	f.must(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool}))
	root := f.aware.StateRoot()
	if err := f.aware.ApplyTx(f.reward(PulseEscrowAddress(pool, m1), 1, "b1")); !errors.Is(err, ErrPulseBondLocked) {
		t.Fatalf("escrow reward with a deferred bond after the split: %v", err)
	}
	if f.aware.StateRoot() != root {
		t.Fatal("a refused escrow reward changed state")
	}
}

// pulseNRStep is one applied tx and its height, as a stored block keeps it.
type pulseNRStep struct {
	tx *mempool.Tx
	h  uint64
}

// pulseNRLog applies txs live and keeps them for a replay.
type pulseNRLog struct {
	f     *pulseFix
	steps []pulseNRStep
}

func (l *pulseNRLog) do(tx *mempool.Tx) {
	l.f.t.Helper()
	l.f.must(tx)
	l.steps = append(l.steps, pulseNRStep{tx, l.f.height})
}

func (l *pulseNRLog) reward(to string, amount float64, ids ...string) {
	l.f.t.Helper()
	tx := l.f.reward(to, amount, ids...)
	l.f.rewardOK(to, amount, ids...)
	l.steps = append(l.steps, pulseNRStep{tx, l.f.height})
}

// replay rebuilds a PULSE state from the steps as the boot path does (PULSE
// txs through ApplyHistoricalTx, rewards through record) and returns its root.
func (l *pulseNRLog) replay(record func(*PulseStateStore, *mempool.Tx, uint64) error) (string, error) {
	re := NewPulseStateStore()
	for _, s := range l.steps {
		var err error
		if s.tx.ContractID == PulseContractID {
			err = re.ApplyHistoricalTx(s.tx, s.h)
		} else {
			err = record(re, s.tx, s.h)
		}
		if err != nil {
			return "", fmt.Errorf("height %d %s: %w", s.h, s.tx.ContractID, err)
		}
	}
	return re.StateRoot(), nil
}

// The boot replay of stored blocks (RecordEscrowFromBlock) rebuilds exactly the
// live PULSE state, so the state root at boot is the published one: rewards
// below and from the network-rewards height, odd amounts, two members, a
// settlement and a reclaim. Recording the whole reward (RecordEscrow, the
// replay before rc1119's fix) does not.
func TestPulseNetworkRewards_HistoricalReplayMatchesLive(t *testing.T) {
	setNetworkRewardsForTest(t, 15)
	f := newPulseFix(t, activeParams())
	pool, m1, m2 := string(f.pool.ID()), string(f.m1.ID()), string(f.m2.ID())
	l := &pulseNRLog{f: f}
	f.height = 12 // PULSE is on (10), the split not yet (15)
	l.do(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool}))
	l.do(f.pulseTx(f.m2, PulseAction{Op: "join", Pool: pool}))
	l.reward(PulseEscrowAddress(pool, m1), 3, "w1")
	f.height = 20
	for i, amt := range []float64{4.56, 3.876, 0.1, 1.23456789} {
		l.reward(PulseEscrowAddress(pool, m1), amt, fmt.Sprint("a", i))
	}
	l.reward(PulseEscrowAddress(pool, m2), 2.00000001, "b1", "b2", "b3")
	body, sig := f.batch(1, 100, []string{proofHex("w1"), proofHex("a0"), proofHex("b1")},
		[]pulse.Weight{{Owner: f.m1.ID(), Weight: 1}, {Owner: f.m2.ID(), Weight: 3}})
	l.do(f.pulseTx(f.pool, PulseAction{Op: "settle", Batch: body, BatchSig: sig}))
	f.height += 100
	l.do(f.pulseTx(f.m1, PulseAction{Op: "reclaim", Proofs: []string{proofHex("a1")}}))

	live := f.ps.StateRoot()
	got, err := l.replay((*PulseStateStore).RecordEscrowFromBlock)
	if err != nil {
		t.Fatalf("boot replay: %v", err)
	}
	if got != live {
		t.Fatal("the boot replay of the stored blocks differs from the live PULSE state")
	}
	if whole, err := l.replay((*PulseStateStore).RecordEscrow); err == nil && whole == live {
		t.Fatal("recording the whole reward matched too: the test does not see the split")
	}
}

// Rule 3 with pooling: with the Security fund at its ceiling the Security share
// goes back to the miner, for a pooled reward into the member's own account, so
// the escrow receives (and records) the share the block alone decides, a
// settlement moves exactly it, and the boot replay rebuilds the live state. A
// reward paid directly is unchanged: the miner gets 87 %.
func TestPulseNetworkRewards_SecurityAtCeilingPaysThePooledMemberDirectly(t *testing.T) {
	setNetworkRewardsForTest(t, 15)
	f := newPulseFix(t, activeParams())
	pool, m1, m2 := string(f.pool.ID()), string(f.m1.ID()), string(f.m2.ID())
	l := &pulseNRLog{f: f}
	l.do(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool}))
	f.accounts.Credit(nrSecurity, 100_000) // at the ceiling
	esc := PulseEscrowAddress(pool, m1)
	l.reward(esc, 4.56, "s1")
	if !near(f.bal(esc), 3.876) || !near(f.bal(m1), 0.0912) || !near(f.bal(nrOps), 0.3648) ||
		!near(f.bal(nrPlay), 0.228) || f.bal(nrSecurity) != 100_000 {
		t.Fatalf("pooled reward at the ceiling: escrow %.8f member %.8f ops %.8f play %.8f security %.8f",
			f.bal(esc), f.bal(m1), f.bal(nrOps), f.bal(nrPlay), f.bal(nrSecurity))
	}
	l.reward(m2, 4.56, "s2") // paid directly: the miner's 85 % and the Security share
	if !near(f.bal(m2), 3.9672) || f.bal(nrSecurity) != 100_000 {
		t.Fatalf("direct reward at the ceiling: miner %.8f security %.8f", f.bal(m2), f.bal(nrSecurity))
	}
	live := f.ps.StateRoot()
	if got, err := l.replay((*PulseStateStore).RecordEscrowFromBlock); err != nil || got != live {
		t.Fatalf("the boot replay at the Security ceiling differs from the live PULSE state (%v)", err)
	}
	body, sig := f.batch(1, 0, []string{proofHex("s1")}, []pulse.Weight{{Owner: f.m1.ID(), Weight: 1}})
	if err := f.apply(f.pulseTx(f.pool, PulseAction{Op: "settle", Batch: body, BatchSig: sig})); err != nil {
		t.Fatalf("settlement at the ceiling: %v", err)
	}
	// The escrow keeps at most the dust its record floors away.
	if f.bal(esc) > 1e-8+1e-12 || f.bal(esc) < -1e-12 || math.Abs(f.bal(m1)-(0.0912+3.876)) > 2e-8 {
		t.Fatalf("after the settlement: escrow %.10f member %.10f", f.bal(esc), f.bal(m1))
	}
}
