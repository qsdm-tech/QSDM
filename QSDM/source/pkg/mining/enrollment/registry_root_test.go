package enrollment

// registry_root_test.go: the rc1118 registry speedups must not change a single
// byte of consensus output. The three functions below are the edc3fd6 (rc1117)
// versions, kept verbatim as references:
//   - StateRoot must hash exactly the bytes the fmt.Fprintf version hashed;
//   - RevokeLegacyOwners must revoke the same records, in the same order;
//   - SweepMaturedUnbonds must release the same records (now in node_id order)
//     and leave the same state.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand"
	"reflect"
	"sort"
	"testing"
)

func stateRootFprintfReference(s *InMemoryState) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.byNodeID) == 0 && len(s.seenEvidence) == 0 {
		return ""
	}

	h := sha256.New()
	_, _ = fmt.Fprintf(h, "qsdm-enrollment-state-v1\nrecords=%d\n", len(s.byNodeID))
	keys := make([]string, 0, len(s.byNodeID))
	for nodeID := range s.byNodeID {
		keys = append(keys, nodeID)
	}
	sort.Strings(keys)
	for _, nodeID := range keys {
		rec := s.byNodeID[nodeID]
		if rec == nil {
			_, _ = fmt.Fprintf(h, "record:%s:<nil>\n", nodeID)
			continue
		}
		_, _ = fmt.Fprintf(h,
			"record\x00node=%s\x00owner=%s\x00operator=%s\x00gpu=%s\x00hmac=%s\x00stake=%d\x00bond=%s\x00required=%d\x00enrolled=%d\x00revoked=%d\x00matures=%d\x00memo=%s\n",
			rec.NodeID,
			rec.Owner,
			rec.OperatorPublicKey,
			rec.GPUUUID,
			hex.EncodeToString(rec.HMACKey),
			rec.StakeDust,
			rec.NormalizedBondMode(),
			rec.RequiredBondDust(),
			rec.EnrolledAtHeight,
			rec.RevokedAtHeight,
			rec.UnbondMaturesAtHeight,
			rec.Memo,
		)
	}

	evidence := make([]string, 0, len(s.seenEvidence))
	for hash := range s.seenEvidence {
		evidence = append(evidence, hex.EncodeToString(hash[:]))
	}
	sort.Strings(evidence)
	_, _ = fmt.Fprintf(h, "evidence=%d\n", len(evidence))
	for _, hash := range evidence {
		_, _ = fmt.Fprintf(h, "evidence:%s\n", hash)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func revokeLegacyOwnersReference(s *InMemoryState, currentHeight uint64) []LegacyOwnerRevocation {
	if currentHeight < LegacyOwnerSunsetHeight {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nodeIDs := make([]string, 0, len(s.byNodeID))
	for nodeID := range s.byNodeID {
		nodeIDs = append(nodeIDs, nodeID)
	}
	sort.Strings(nodeIDs)

	var revoked []LegacyOwnerRevocation
	for _, nodeID := range nodeIDs {
		rec := s.byNodeID[nodeID]
		if rec == nil || !rec.Active() || canonicalWalletOwner(rec.Owner) {
			continue
		}
		rec.RevokedAtHeight = LegacyOwnerSunsetHeight
		rec.UnbondMaturesAtHeight = LegacyOwnerSunsetHeight + UnbondWindow
		delete(s.byGPUActive, rec.GPUUUID)
		revoked = append(revoked, LegacyOwnerRevocation{
			NodeID:    rec.NodeID,
			Owner:     rec.Owner,
			GPUUUID:   rec.GPUUUID,
			StakeDust: rec.StakeDust,
		})
	}
	return revoked
}

func sweepMaturedUnbondsReference(s *InMemoryState, currentHeight uint64) []UnbondRelease {
	s.mu.Lock()
	defer s.mu.Unlock()
	var released []UnbondRelease
	for nodeID, rec := range s.byNodeID {
		if rec.MatureForUnbond(currentHeight) {
			released = append(released, UnbondRelease{
				NodeID:    nodeID,
				Owner:     rec.Owner,
				StakeDust: rec.StakeDust,
			})
			delete(s.byNodeID, nodeID)
		}
	}
	return released
}

// rootTestString returns a short string that often holds bytes fmt or a naive
// encoder could treat specially: NUL, newline, '%', invalid UTF-8, multibyte.
func rootTestString(r *rand.Rand) string {
	alphabet := []string{"a", "Z", "0", "9", "-", "_", "\x00", "\n", "%", "%d", "%s", "\xff", "\xc3", "é", "日", " ", ":", "="}
	n := r.Intn(12)
	out := ""
	for i := 0; i < n; i++ {
		out += alphabet[r.Intn(len(alphabet))]
	}
	return out
}

func rootTestUint(r *rand.Rand) uint64 {
	switch r.Intn(6) {
	case 0:
		return 0
	case 1:
		return math.MaxUint64
	case 2:
		return uint64(r.Intn(10))
	default:
		return r.Uint64() >> uint(r.Intn(64))
	}
}

// rootTestState builds a random registry. Owners are canonical wallet
// addresses or legacy aliases; records are active, revoked or mature.
func rootTestState(r *rand.Rand, maxRecords int) *InMemoryState {
	s := NewInMemoryState()
	n := r.Intn(maxRecords + 1)
	modes := []BondMode{"", BondModeUpfront, BondModeMiningRewards, BondMode(rootTestString(r))}
	for i := 0; i < n; i++ {
		owner := fmt.Sprintf("%064x", r.Intn(4))
		if r.Intn(3) == 0 {
			owner = "legacy-" + rootTestString(r) // not a canonical wallet owner
		}
		var hmacKey []byte
		switch r.Intn(4) {
		case 0:
			hmacKey = nil
		case 1:
			hmacKey = []byte{}
		default:
			hmacKey = make([]byte, 1+r.Intn(40))
			r.Read(hmacKey)
		}
		rec := &EnrollmentRecord{
			NodeID:            fmt.Sprintf("n%03d", i) + rootTestString(r),
			Owner:             owner,
			OperatorPublicKey: rootTestString(r),
			GPUUUID:           fmt.Sprintf("GPU-%03d", i) + rootTestString(r),
			HMACKey:           hmacKey,
			StakeDust:         rootTestUint(r),
			BondMode:          modes[r.Intn(len(modes))],
			RequiredStakeDust: rootTestUint(r),
			EnrolledAtHeight:  rootTestUint(r),
			Memo:              rootTestString(r),
		}
		if r.Intn(3) == 0 {
			rec.RequiredStakeDust = 0 // RequiredBondDust falls back to the minimum
		}
		if r.Intn(2) == 0 {
			rec.RevokedAtHeight = 1 + uint64(r.Intn(1_000))
			rec.UnbondMaturesAtHeight = rec.RevokedAtHeight + uint64(r.Intn(2_000))
		} else {
			s.byGPUActive[rec.GPUUUID] = rec.NodeID
		}
		s.byNodeID[rec.NodeID] = rec
	}
	for i := r.Intn(4); i > 0; i-- {
		var key [32]byte
		r.Read(key[:])
		s.seenEvidence[key] = true
	}
	return s
}

func cloneForTest(t *testing.T, s *InMemoryState) *InMemoryState {
	t.Helper()
	c, ok := s.Clone().(*InMemoryState)
	if !ok {
		t.Fatal("Clone did not return *InMemoryState")
	}
	return c
}

func TestStateRootMatchesFprintfReference(t *testing.T) {
	r := rand.New(rand.NewSource(20261120))
	check := func(name string, s *InMemoryState) {
		t.Helper()
		got, want := s.StateRoot(), stateRootFprintfReference(s)
		if got != want {
			t.Fatalf("%s: StateRoot %q, fmt reference %q", name, got, want)
		}
	}

	check("empty", NewInMemoryState())
	evidenceOnly := NewInMemoryState()
	evidenceOnly.seenEvidence[[32]byte{1}] = true
	check("evidence only", evidenceOnly)
	withNil := NewInMemoryState()
	withNil.byNodeID["nil-record"] = nil
	withNil.byNodeID["a"] = &EnrollmentRecord{NodeID: "a"}
	check("nil record", withNil)
	extremes := NewInMemoryState()
	extremes.byNodeID["x"] = &EnrollmentRecord{NodeID: "x", StakeDust: math.MaxUint64,
		RequiredStakeDust: math.MaxUint64, EnrolledAtHeight: math.MaxUint64,
		RevokedAtHeight: math.MaxUint64, UnbondMaturesAtHeight: math.MaxUint64,
		HMACKey: []byte{0, 0xff}, OperatorPublicKey: "\x00\n%s%d\xff"}
	check("extremes", extremes)

	for i := 0; i < 500; i++ {
		check(fmt.Sprintf("random %d", i), rootTestState(r, 40))
	}
}

func TestRevokeLegacyOwnersMatchesReference(t *testing.T) {
	r := rand.New(rand.NewSource(171500))
	for i := 0; i < 300; i++ {
		base := rootTestState(r, 30)
		ref, got := cloneForTest(t, base), cloneForTest(t, base)
		h := LegacyOwnerSunsetHeight + uint64(r.Intn(3))
		if r.Intn(5) == 0 {
			h = LegacyOwnerSunsetHeight - 1
		}
		wantRevoked := revokeLegacyOwnersReference(ref, h)
		gotRevoked := got.RevokeLegacyOwners(h)
		if !reflect.DeepEqual(gotRevoked, wantRevoked) {
			t.Fatalf("state %d: revoked %+v, reference %+v", i, gotRevoked, wantRevoked)
		}
		if gr, wr := stateRootFprintfReference(got), stateRootFprintfReference(ref); gr != wr {
			t.Fatalf("state %d: root after revoke %s, reference %s", i, gr, wr)
		}
		if !reflect.DeepEqual(got.byGPUActive, ref.byGPUActive) {
			t.Fatalf("state %d: gpu index differs after revoke", i)
		}
	}
}

// TestCloneIsDeepAndEqual: the clone (records and HMAC keys copied into two
// shared blocks) has the same root and records as its source, a key of length
// 0 comes back nil as before, and nothing written to the clone (fields, key
// bytes, appends to a key) reaches the source or a neighbouring key.
func TestCloneIsDeepAndEqual(t *testing.T) {
	r := rand.New(rand.NewSource(874))
	for i := 0; i < 200; i++ {
		base := rootTestState(r, 30)
		before := stateRootFprintfReference(base)
		baseKeys := map[string][]byte{}
		for id, rec := range base.byNodeID {
			baseKeys[id] = append([]byte(nil), rec.HMACKey...)
		}

		c := cloneForTest(t, base)
		if got := stateRootFprintfReference(c); got != before {
			t.Fatalf("state %d: clone root %s, source %s", i, got, before)
		}
		if len(c.byNodeID) != len(base.byNodeID) || !reflect.DeepEqual(c.byGPUActive, base.byGPUActive) ||
			!reflect.DeepEqual(c.seenEvidence, base.seenEvidence) {
			t.Fatalf("state %d: clone maps differ from the source", i)
		}
		for id, rec := range c.byNodeID {
			src := base.byNodeID[id]
			if rec == src {
				t.Fatalf("state %d: clone shares record %q with the source", i, id)
			}
			if len(src.HMACKey) == 0 && rec.HMACKey != nil {
				t.Fatalf("state %d: empty key of %q is not nil in the clone", i, id)
			}
			want := *src
			got := *rec
			want.HMACKey, got.HMACKey = nil, nil
			if !reflect.DeepEqual(got, want) || !bytes.Equal(rec.HMACKey, src.HMACKey) {
				t.Fatalf("state %d: clone record %q differs from the source", i, id)
			}
		}

		// Write everything the clone holds.
		for _, rec := range c.byNodeID {
			rec.StakeDust++
			rec.Memo += "x"
			for j := range rec.HMACKey {
				rec.HMACKey[j] ^= 0xff
			}
		}
		for _, rec := range c.byNodeID {
			rec.HMACKey = append(rec.HMACKey, 0xaa, 0xbb)
		}
		for id, rec := range c.byNodeID {
			n := len(baseKeys[id])
			for j := 0; j < n; j++ {
				if rec.HMACKey[j] != baseKeys[id][j]^0xff {
					t.Fatalf("state %d: key of %q was overwritten through a neighbour's append", i, id)
				}
			}
		}
		if got := stateRootFprintfReference(base); got != before {
			t.Fatalf("state %d: writing the clone changed the source root", i)
		}
		for id, rec := range base.byNodeID {
			if !bytes.Equal(rec.HMACKey, baseKeys[id]) {
				t.Fatalf("state %d: writing the clone changed the source key of %q", i, id)
			}
		}
	}
}

func TestSweepMaturedUnbondsMatchesReferenceSet(t *testing.T) {
	r := rand.New(rand.NewSource(201600))
	for i := 0; i < 300; i++ {
		base := rootTestState(r, 30)
		ref, got := cloneForTest(t, base), cloneForTest(t, base)
		h := uint64(r.Intn(3_000))
		want := sweepMaturedUnbondsReference(ref, h)
		sort.Slice(want, func(a, b int) bool { return want[a].NodeID < want[b].NodeID })
		gotReleased := got.SweepMaturedUnbonds(h)
		if len(want) == 0 {
			want = nil
		}
		if !reflect.DeepEqual(gotReleased, want) {
			t.Fatalf("state %d at %d: released %+v, reference (sorted) %+v", i, h, gotReleased, want)
		}
		if gr, wr := stateRootFprintfReference(got), stateRootFprintfReference(ref); gr != wr {
			t.Fatalf("state %d: root after sweep %s, reference %s", i, gr, wr)
		}
	}
}
