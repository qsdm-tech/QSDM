package enrollment

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// Benchmarks for the per-block registry work every node does (follower path):
// the enrollment state root, the clone for speculative replay, and the sealed
// hook's scans. Records carry a retained ML-DSA-87 operator key (2,592 bytes,
// 5,184 hex characters), as signed enrollments on the live network do.
//
//	go test -run '^$' -bench 'Registry' -benchtime 3x ./pkg/mining/enrollment/

var benchOperatorKey = strings.Repeat("ab", 2592)

func benchState(b *testing.B, n int) *InMemoryState {
	b.Helper()
	s := NewInMemoryState()
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("bench-node-%07d", i)
		rec := EnrollmentRecord{
			NodeID:            id,
			Owner:             fmt.Sprintf("%064x", i),
			OperatorPublicKey: benchOperatorKey,
			GPUUUID:           "GPU-" + id,
			HMACKey:           bytes.Repeat([]byte{byte(i)}, 32),
			BondMode:          BondModeMiningRewards,
			EnrolledAtHeight:  uint64(1_195_000 + i%1_000),
			Memo:              "bench",
		}
		if err := s.ApplyEnroll(rec); err != nil {
			b.Fatal(err)
		}
	}
	return s
}

func benchSizes() []int { return []int{10_000, 100_000} }

func BenchmarkRegistryStateRoot(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(fmt.Sprintf("records=%d", n), func(b *testing.B) {
			s := benchState(b, n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = s.StateRoot()
			}
		})
	}
}

func BenchmarkRegistryClone(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(fmt.Sprintf("records=%d", n), func(b *testing.B) {
			s := benchState(b, n)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = s.Clone()
			}
		})
	}
}

func BenchmarkRegistrySealedHookScans(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(fmt.Sprintf("records=%d", n), func(b *testing.B) {
			s := benchState(b, n)
			h := uint64(1_200_000) // prune rule active; nothing old enough, nothing matures
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = s.RevokeLegacyOwners(h)
				_ = s.PruneUnfundedDeferred(h)
				_ = s.SweepMaturedUnbonds(h)
			}
		})
	}
}
