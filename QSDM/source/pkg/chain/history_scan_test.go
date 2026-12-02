package chain

import "testing"

// ValidateTransitionBlock is the follower's own check: the same verdict as
// validateTransitionBlock on good and bad blocks, and it changes nothing.
func TestValidateTransitionBlockIsTheFollowersCheck(t *testing.T) {
	fx := newTransitionFixture(t)
	epochs := fx.policy.Schedule()
	wrongProducer := *fx.blocks[4]
	wrongProducer.ProducerAuth = BFTWireAuth{}
	wrongProducer.Hash = computeBlockHash(&wrongProducer)
	if err := SignBlock(&wrongProducer, fx.oldKey); err != nil {
		t.Fatal(err)
	}
	unsigned := *fx.blocks[4]
	unsigned.ProducerAuth = BFTWireAuth{}
	badCheckpoint := *fx.blocks[2]
	badCheckpoint.StateRoot = "other"
	badCheckpoint.Hash = computeBlockHash(&badCheckpoint)
	if err := SignBlock(&badCheckpoint, fx.oldKey); err != nil {
		t.Fatal(err)
	}
	badSig := *fx.blocks[3]
	badSig.ProducerAuth.Signature = append([]byte(nil), badSig.ProducerAuth.Signature...)
	badSig.ProducerAuth.Signature[3] ^= 1
	cases := []struct {
		name string
		b    *Block
		ok   bool
	}{
		{"genesis", fx.blocks[0], true}, {"historical", fx.blocks[1], true}, {"checkpoint", fx.blocks[2], true},
		{"replacement", fx.blocks[3], true}, {"wrong producer", &wrongProducer, false}, {"unsigned in schedule", &unsigned, false},
		{"checkpoint hash", &badCheckpoint, false}, {"bad signature", &badSig, false},
	}
	for _, tc := range cases {
		before := computeBlockHash(tc.b)
		got, want := ValidateTransitionBlock(epochs, tc.b), validateTransitionBlock(epochs, tc.b)
		if (got == nil) != tc.ok || (want == nil) != tc.ok || (got != nil && got.Error() != want.Error()) {
			t.Errorf("%s: ValidateTransitionBlock %v, validateTransitionBlock %v, want ok %v", tc.name, got, want, tc.ok)
		}
		if computeBlockHash(tc.b) != before {
			t.Errorf("%s: the block changed", tc.name)
		}
	}
}

// The size views count what the stores hold: applied task actions, senders
// with a nonce, recovery action IDs, consumed pooled proofs and receipts.
func TestHistoryScanSizeViews(t *testing.T) {
	var nilTasks *TaskStateStore
	var nilRecovery *RecoveryCapsuleStateStore
	if a, b := nilTasks.GuardSizes(); a != 0 || b != 0 || nilRecovery.GuardSize() != 0 {
		t.Fatal("nil stores are not empty")
	}
	if p, r, b := nilTasks.PooledSettlementSizes(); p+r+b != 0 {
		t.Fatal("nil store has pooled entries")
	}
	s := NewTaskStateStore()
	for i, a := range []TaskAction{
		{ID: "a1", Sender: "alice", TaskID: "t", Action: "stake", Amount: 1, Nonce: 1, Timestamp: "x"},
		{ID: "a2", Sender: "alice", TaskID: "t", Action: "stake", Amount: 1, Nonce: 2, Timestamp: "x"},
		{ID: "b1", Sender: "bob", TaskID: "t", Action: "stake", Amount: 1, Timestamp: "x"},             // no nonce: no sender entry
		{ID: "a1", Sender: "alice", TaskID: "t", Action: "stake", Amount: 1, Nonce: 3, Timestamp: "x"}, // duplicate
	} {
		err := s.ApplyAction(a)
		if (err == nil) != (i < 3) {
			t.Fatalf("action %d: %v", i, err)
		}
	}
	if ids, senders := s.GuardSizes(); ids != 3 || senders != 1 {
		t.Fatalf("guard sizes %d %d", ids, senders)
	}
	s.settledPooledProofs["p"] = "a1"
	s.settledPooledReceipts["r1"], s.settledPooledReceipts["r2"] = "p", "p"
	s.pooledRelayBindings["c"] = PooledRelayBinding{}
	if p, r, b := s.PooledSettlementSizes(); p != 1 || r != 2 || b != 1 {
		t.Fatalf("pooled sizes %d %d %d", p, r, b)
	}
	rec := NewRecoveryCapsuleStateStore()
	rec.actionIDs["x"], rec.actionIDs["y"] = struct{}{}, struct{}{}
	if rec.GuardSize() != 2 {
		t.Fatal(rec.GuardSize())
	}
}
