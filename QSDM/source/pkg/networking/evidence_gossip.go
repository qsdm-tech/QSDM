package networking

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// EvidenceGossipIngress validates inbound consensus evidence gossip: JSON decode,
// deduplication, optional per-peer rate limits, and submission to EvidenceManager.
type EvidenceGossipIngress struct {
	em  *chain.EvidenceManager
	rep *ReputationTracker

	mu   sync.Mutex
	gate *ingressGate // guarded by mu
}

// EvidenceGossipConfig limits memory and spam from evidence gossip.
type EvidenceGossipConfig struct {
	MaxSeenEntries int           // cap for dedupe map (oldest evicted)
	SeenEntryTTL   time.Duration // drop dedupe entries after this age
	RateWindow     time.Duration // sliding window for per-peer counts
	MaxPerWindow   int           // evidence messages per peer per window (0 = unlimited)
}

// DefaultEvidenceGossipConfig returns sensible defaults.
func DefaultEvidenceGossipConfig() EvidenceGossipConfig {
	return EvidenceGossipConfig{
		MaxSeenEntries: 100_000,
		SeenEntryTTL:   24 * time.Hour,
		RateWindow:     time.Minute,
		MaxPerWindow:   64,
	}
}

// NewEvidenceGossipIngress builds an evidence gossip handler.
func NewEvidenceGossipIngress(em *chain.EvidenceManager, rep *ReputationTracker, cfg EvidenceGossipConfig) *EvidenceGossipIngress {
	if cfg.MaxSeenEntries <= 0 {
		cfg.MaxSeenEntries = 100_000
	}
	if cfg.SeenEntryTTL <= 0 {
		cfg.SeenEntryTTL = 24 * time.Hour
	}
	if cfg.RateWindow <= 0 {
		cfg.RateWindow = time.Minute
	}
	if cfg.MaxPerWindow <= 0 {
		cfg.MaxPerWindow = 64
	}
	return &EvidenceGossipIngress{
		em:   em,
		rep:  rep,
		gate: newIngressGate(cfg.MaxSeenEntries, cfg.SeenEntryTTL, cfg.RateWindow, cfg.MaxPerWindow),
	}
}

// HandlePeerMessage decodes evidence JSON, enforces dedupe and rate limits, then processes.
func (eg *EvidenceGossipIngress) HandlePeerMessage(peerID string, payload []byte) error {
	// Drop banned peers before any parsing or state mutation. Without this
	// the tracker recorded bans that nothing ever read, so a peer driven
	// past the ban threshold kept being served exactly like an honest one.
	if eg.rep != nil && eg.rep.IsBanned(peerID) {
		return fmt.Errorf("evidence gossip refused: peer %s is banned", peerID)
	}

	var ev chain.ConsensusEvidence
	if err := json.Unmarshal(payload, &ev); err != nil {
		if eg.rep != nil {
			eg.rep.RecordEvent(peerID, EventInvalidTx, 0)
		}
		return fmt.Errorf("evidence gossip decode: %w", err)
	}

	// The cheap checks come first, so a copy of evidence this node has, or a
	// message over the author's quota, never costs a signature check. The ID
	// names the offence and is safe to compute on an unproven message.
	id := chain.StableEvidenceID(ev)
	now := time.Now()

	eg.mu.Lock()
	dup := eg.gate.handled(id, now)
	allowed := dup || eg.gate.allow(peerID, now)
	eg.mu.Unlock()
	if dup {
		return fmt.Errorf("duplicate evidence gossip: %s", id)
	}
	if !allowed {
		if eg.rep != nil {
			eg.rep.RecordEvent(peerID, EventProtocolViolation, 0)
		}
		return fmt.Errorf("evidence gossip rate limited for peer %s", peerID)
	}

	// This message came from a stranger, so it has to prove itself before it
	// can cost anyone their bond. It is remembered only after that, so an
	// unprovable accusation can never take the place of the genuine one.
	if err := chain.ValidateUntrustedEvidence(ev); err != nil {
		if eg.rep != nil {
			eg.rep.RecordEvent(peerID, EventProtocolViolation, 0)
		}
		return fmt.Errorf("evidence gossip refused from peer %s: %w", peerID, err)
	}
	eg.mu.Lock()
	eg.gate.mark(id, now)
	eg.mu.Unlock()

	_, err := eg.em.Process(ev)
	if err != nil {
		// Duplicate at manager layer (race) or validation failure
		if eg.rep != nil {
			eg.rep.RecordEvent(peerID, EventInvalidTx, 0)
		}
		return err
	}
	// A fork witness proves nothing and costs its author nothing, so it earns
	// no reputation either.
	if eg.rep != nil && ev.Type != chain.EvidenceForkWitness {
		eg.rep.RecordEvent(peerID, EventValidBlock, 0)
	}
	return nil
}
