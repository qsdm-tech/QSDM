package chain

import (
	"errors"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
)

// The producer's PULSE join policy (pulse_admission.go). Mempool only: the same transactions still apply in a
// block, so full nodes need no change.
func TestPulseJoinPolicy(t *testing.T) {
	f := newPulseFix(t, activeParams())
	t.Cleanup(func() { SetPulseAdmissionState(nil, nil); SetPulseAdmissionEnrollment(nil) })
	SetPulseAdmissionState(f.ps, func() uint64 { return f.height })
	SetPulseAdmissionEnrollment(f.state.OwnsActiveEnrollment)
	admit := PulseAdmissionChecker(nil)
	pool := string(f.pool.ID())
	m1, m2 := string(f.m1.ID()), string(f.m2.ID())

	// An owner without an enrollment: the join is not taken.
	join1 := f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool})
	if err := admit(join1); !errors.Is(err, ErrPulseNotEnrolled) {
		t.Fatalf("join without an enrollment: %v", err)
	}

	// The pool-miner flow: enroll (Hive's default, a deferred bond), then join.
	if err := f.state.ApplyEnroll(enrollment.EnrollmentRecord{NodeID: "rig-1", Owner: m1, GPUUUID: "GPU-1",
		BondMode: enrollment.BondModeMiningRewards, RequiredStakeDust: mining.MinEnrollStakeDust}); err != nil {
		t.Fatal(err)
	}
	if err := admit(join1); err != nil {
		t.Fatalf("an enrolled owner's join: %v", err)
	}
	f.must(join1)
	if p, ok := f.ps.MemberPool(m1); !ok || p != pool {
		t.Fatal("the join did not make the owner a member")
	}

	// A join to the pool the owner is already in.
	if err := admit(f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool})); !errors.Is(err, ErrPulseAlreadyMember) {
		t.Fatalf("second join to the same pool: %v", err)
	}

	// A leave from an owner in no pool; a leave from a member.
	if err := admit(f.pulseTx(f.m2, PulseAction{Op: "leave"})); !errors.Is(err, ErrPulseNotMember) {
		t.Fatalf("leave from a non-member: %v", err)
	}
	leave1 := f.pulseTx(f.m1, PulseAction{Op: "leave"})
	if err := admit(leave1); err != nil {
		t.Fatalf("leave from a member: %v", err)
	}
	f.must(leave1)

	// A revoked enrollment does not count.
	if err := f.state.ApplyUnenroll("rig-1", f.height); err != nil {
		t.Fatal(err)
	}
	rejoin := f.pulseTx(f.m1, PulseAction{Op: "join", Pool: pool})
	if err := admit(rejoin); !errors.Is(err, ErrPulseNotEnrolled) {
		t.Fatalf("join with only a revoked enrollment: %v", err)
	}

	// Admission only: a block still applies a join from an owner without an enrollment.
	if err := f.apply(f.pulseTx(f.m2, PulseAction{Op: "join", Pool: pool})); err != nil {
		t.Fatalf("a block refused a join the policy would not take: %v", err)
	}
	if _, ok := f.ps.MemberPool(m2); !ok {
		t.Fatal("block join did not apply")
	}

	// Without the enrollment lookup (a node that is not a producer) joins are not checked against enrollments;
	// without the admission state nothing PULSE-specific is checked, as before.
	SetPulseAdmissionEnrollment(nil)
	if err := admit(rejoin); err != nil {
		t.Fatalf("join without the lookup installed: %v", err)
	}
	SetPulseAdmissionState(nil, nil)
	if err := admit(f.pulseTx(f.m2, PulseAction{Op: "join", Pool: pool})); err != nil {
		t.Fatalf("join without admission state: %v", err)
	}
}

func TestOwnsActiveEnrollment(t *testing.T) {
	s := enrollment.NewInMemoryState()
	if s.OwnsActiveEnrollment("alice") || s.OwnsActiveEnrollment("") {
		t.Fatal("empty registry")
	}
	if err := s.ApplyEnroll(enrollment.EnrollmentRecord{NodeID: "a1", Owner: "alice", GPUUUID: "GPU-a1",
		StakeDust: mining.MinEnrollStakeDust}); err != nil {
		t.Fatal(err)
	}
	if !s.OwnsActiveEnrollment("alice") || s.OwnsActiveEnrollment("bob") {
		t.Fatal("lookup by owner")
	}
	if err := s.ApplyUnenroll("a1", 5); err != nil {
		t.Fatal(err)
	}
	if s.OwnsActiveEnrollment("alice") {
		t.Fatal("a revoked record counted")
	}
	var nilState *enrollment.InMemoryState
	if nilState.OwnsActiveEnrollment("alice") {
		t.Fatal("nil registry")
	}
}
