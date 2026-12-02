package chain

import "testing"

func TestPendingProposalStoreDropsConflictingBodiesForOneVoteValue(t *testing.T) {
	store := NewPendingProposalStore()
	const height uint64 = 42
	const vote = "shared-state-root"
	first := &Block{Height: height, Hash: "body-a", StateRoot: vote}
	second := &Block{Height: height, Hash: "body-b", StateRoot: vote}

	store.Put(height, vote, first)
	store.Put(height, vote, first) // the same body again is fine
	if got, ok := store.Get(height, vote); !ok || got.Hash != "body-a" {
		t.Fatalf("first body not stored: %v %v", got, ok)
	}

	store.Put(height, vote, second)
	if got, ok := store.Get(height, vote); ok {
		t.Fatalf("a second body for the same vote value replaced the slot: %s", got.Hash)
	}
	if !store.Conflicted(height, vote) {
		t.Fatal("conflict not recorded")
	}
	store.Put(height, vote, first)
	if _, ok := store.Get(height, vote); ok {
		t.Fatal("a conflicted slot was refilled")
	}

	other := &Block{Height: height, Hash: "body-c", StateRoot: "other-root"}
	store.Put(height, "other-root", other)
	if got, ok := store.Get(height, "other-root"); !ok || got.Hash != "body-c" {
		t.Fatalf("other vote value lost: %v %v", got, ok)
	}

	store.RemoveHeight(height)
	if store.Conflicted(height, vote) {
		t.Fatal("conflict mark survived RemoveHeight")
	}
	store.Put(height, vote, second)
	if got, ok := store.Get(height, vote); !ok || got.Hash != "body-b" {
		t.Fatalf("slot not reusable after RemoveHeight: %v %v", got, ok)
	}
}
