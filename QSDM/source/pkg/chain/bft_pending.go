package chain

import (
	"sync"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// PendingProposalStore retains block bodies learned from gossiped proposals (keyed by height
// and vote value — typically StateRoot — so followers can resolve what validators voted on).
//
// The vote value names a state, not a block: two bodies that seal the same
// StateRoot share one slot. A second body with a different block hash for a
// slot that already holds one is a conflicting proposal, so the slot is marked
// conflicted and Get returns nothing for it until the height is removed. The
// follower then takes that height through normal block sync instead of
// appending whichever body arrived last.
type PendingProposalStore struct {
	mu sync.RWMutex
	// height -> vote value (e.g. state root) -> block body
	by map[uint64]map[string]*Block
	// height -> vote value -> true when two different bodies were offered
	conflicted map[uint64]map[string]bool
}

// NewPendingProposalStore creates an empty proposal cache.
func NewPendingProposalStore() *PendingProposalStore {
	return &PendingProposalStore{
		by:         make(map[uint64]map[string]*Block),
		conflicted: make(map[uint64]map[string]bool),
	}
}

// Put stores a shallow copy of the block for the given height and vote value.
// The same body (same block hash) may be stored again; a different body for an
// occupied slot marks the slot conflicted and drops it.
func (s *PendingProposalStore) Put(height uint64, voteValue string, b *Block) {
	if s == nil || b == nil || voteValue == "" {
		return
	}
	cp := *b
	if len(b.Transactions) > 0 {
		cp.Transactions = append([]*mempool.Tx(nil), b.Transactions...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conflicted == nil {
		s.conflicted = make(map[uint64]map[string]bool)
	}
	if s.conflicted[height][voteValue] {
		return
	}
	inner, ok := s.by[height]
	if !ok {
		inner = make(map[string]*Block)
		s.by[height] = inner
	}
	if existing, ok := inner[voteValue]; ok && existing != nil && existing.Hash != cp.Hash {
		delete(inner, voteValue)
		marks, ok := s.conflicted[height]
		if !ok {
			marks = make(map[string]bool)
			s.conflicted[height] = marks
		}
		marks[voteValue] = true
		return
	}
	inner[voteValue] = &cp
}

// Conflicted reports whether two different bodies were offered for this
// height and vote value.
func (s *PendingProposalStore) Conflicted(height uint64, voteValue string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.conflicted[height][voteValue]
}

// Get returns a stored block for this height and vote value, if any.
func (s *PendingProposalStore) Get(height uint64, voteValue string) (*Block, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	inner, ok := s.by[height]
	if !ok {
		return nil, false
	}
	b, ok := inner[voteValue]
	if !ok || b == nil {
		return nil, false
	}
	return b, true
}

// RemoveHeight drops all cached proposals at the given height.
func (s *PendingProposalStore) RemoveHeight(height uint64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.by, height)
	delete(s.conflicted, height)
}

// PruneHeightsBelow removes cached proposals with height strictly less than keepMinHeight.
func (s *PendingProposalStore) PruneHeightsBelow(keepMinHeight uint64) {
	if s == nil || keepMinHeight == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for h := range s.by {
		if h < keepMinHeight {
			delete(s.by, h)
		}
	}
	for h := range s.conflicted {
		if h < keepMinHeight {
			delete(s.conflicted, h)
		}
	}
}
