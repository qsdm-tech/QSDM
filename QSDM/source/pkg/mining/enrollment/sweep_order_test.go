package enrollment

import (
	"bytes"
	"fmt"
	"sort"
	"testing"
)

// TestInMemoryState_SweepMaturedUnbondsNodeIDOrder: the sweep returns its
// releases in node_id order every time, whatever order the records went in and
// whatever order the map hands them out (report of 2026-11-19). Records that are active or
// not yet mature stay.
func TestInMemoryState_SweepMaturedUnbondsNodeIDOrder(t *testing.T) {
	const n = 40
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		// Inserted in reverse, with names whose byte order differs from the
		// insertion order.
		ids = append(ids, fmt.Sprintf("node-%02d-%c", n-i, 'z'-rune(i%26)))
	}
	want := append([]string(nil), ids...)
	sort.Strings(want)

	for run := 0; run < 50; run++ {
		s := NewInMemoryState()
		for i, id := range ids {
			rec := EnrollmentRecord{NodeID: id, Owner: "q1", GPUUUID: "GPU-" + id,
				HMACKey: bytes.Repeat([]byte{1}, 32), StakeDust: uint64(1_000 + i)}
			if err := s.ApplyEnroll(rec); err != nil {
				t.Fatal(err)
			}
			if err := s.ApplyUnenroll(id, 10); err != nil {
				t.Fatal(err)
			}
		}
		// Two records that must stay: one active, one maturing later.
		_ = s.ApplyEnroll(EnrollmentRecord{NodeID: "active", Owner: "q1", GPUUUID: "GPU-active",
			HMACKey: bytes.Repeat([]byte{2}, 32), StakeDust: 5})
		_ = s.ApplyEnroll(EnrollmentRecord{NodeID: "later", Owner: "q1", GPUUUID: "GPU-later",
			HMACKey: bytes.Repeat([]byte{3}, 32), StakeDust: 6})
		_ = s.ApplyUnenroll("later", 11)

		got := s.SweepMaturedUnbonds(10 + UnbondWindow)
		if len(got) != n {
			t.Fatalf("run %d: released %d, want %d", run, len(got), n)
		}
		for i, r := range got {
			if r.NodeID != want[i] {
				t.Fatalf("run %d: release %d is %q, want %q (node_id order)", run, i, r.NodeID, want[i])
			}
		}
		if rec, _ := s.Lookup("active"); rec == nil {
			t.Fatalf("run %d: the active record was swept", run)
		}
		if rec, _ := s.Lookup("later"); rec == nil {
			t.Fatalf("run %d: the record maturing later was swept", run)
		}
		if again := s.SweepMaturedUnbonds(10 + UnbondWindow); again != nil {
			t.Fatalf("run %d: a second sweep released %d", run, len(again))
		}
	}
}
