package chain

// enrollment_sweep_order_test.go: the unbond sweep credits each matured stake
// back with a float64 addition (pre-dust accounts), and the account state root
// prints balances with %f. Two stakes credited to one owner in a different order
// can round differently, so the order must be the same on every node: node_id
// order (report of 2026-11-19). The numbers are the report's: stakes of 356,490,987 and
// 178,245,493 dust, and a balance of 0.99999969999999971 CELL, where
// (x+A)+B prints 6.347365 and (x+B)+A prints 6.347364.

import (
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

const sweepOrderOwner = "5ca1ab1e5ca1ab1e5ca1ab1e5ca1ab1e5ca1ab1e5ca1ab1e5ca1ab1e5ca1ab1e"

const (
	sweepOrderBalance = 0.99999969999999971
	sweepOrderStakeB  = uint64(356_490_987) // node-b, the larger node_id
	sweepOrderStakeA  = uint64(178_245_493) // node-a, the smaller node_id
	sweepOrderRevoked = uint64(1_000)
)

// sweepOrderFixture builds one owner with two revoked deferred-bond records
// that mature in the same sweep. node-b is inserted first.
func sweepOrderFixture(t *testing.T) *EnrollmentApplier {
	t.Helper()
	accounts := NewAccountStore()
	accounts.Credit(sweepOrderOwner, sweepOrderBalance)
	state := enrollment.NewInMemoryState()
	for _, r := range []struct {
		node string
		gpu  string
		dust uint64
	}{
		{"node-b", "GPU-sweep-order-b", sweepOrderStakeB},
		{"node-a", "GPU-sweep-order-a", sweepOrderStakeA},
	} {
		rec := enrollment.EnrollmentRecord{
			NodeID:           r.node,
			Owner:            sweepOrderOwner,
			GPUUUID:          r.gpu,
			HMACKey:          make([]byte, 32),
			StakeDust:        r.dust,
			BondMode:         enrollment.BondModeMiningRewards,
			EnrolledAtHeight: 100,
		}
		if err := state.ApplyEnroll(rec); err != nil {
			t.Fatalf("enroll %s: %v", r.node, err)
		}
		if err := state.ApplyUnenroll(r.node, sweepOrderRevoked); err != nil {
			t.Fatalf("unenroll %s: %v", r.node, err)
		}
	}
	return NewEnrollmentApplier(accounts, state)
}

func TestSweepMaturedEnrollmentsCreditOrderIsDeterministic(t *testing.T) {
	// The two orders really do give two different roots.
	b := dustToBalance(sweepOrderStakeB)
	a := dustToBalance(sweepOrderStakeA)
	if (sweepOrderBalance+b)+a == (sweepOrderBalance+a)+b {
		t.Fatal("fixture: the two credit orders give the same float64; the test would prove nothing")
	}
	want := (sweepOrderBalance + a) + b // node-a first, then node-b

	mature := sweepOrderRevoked + enrollment.UnbondWindow
	roots := map[string]int{}
	orders := map[string]int{}
	balances := map[float64]int{}
	for i := 0; i < 200; i++ {
		ap := sweepOrderFixture(t)
		released, err := ap.SweepMaturedEnrollments(mature)
		if err != nil {
			t.Fatalf("run %d: sweep: %v", i, err)
		}
		order := ""
		for _, r := range released {
			order += r.NodeID + " "
		}
		orders[order]++
		acc, ok := ap.Accounts.Get(sweepOrderOwner)
		if !ok {
			t.Fatalf("run %d: owner account missing", i)
		}
		balances[acc.Balance]++
		roots[ap.Accounts.StateRoot()]++
	}
	if len(roots) != 1 {
		t.Errorf("200 identical sweeps gave %d different account state roots: %v (orders %v)", len(roots), roots, orders)
	}
	if len(orders) != 1 || orders["node-a node-b "] != 200 {
		t.Errorf("release orders %v, want node-a then node-b every time", orders)
	}
	if len(balances) != 1 || balances[want] != 200 {
		t.Errorf("balances %v, want %.17g every time (node-a credited first)", balances, want)
	}
}
