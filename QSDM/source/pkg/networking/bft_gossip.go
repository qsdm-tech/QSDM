package networking

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

// BFTTopicName is the GossipSub topic for vote-driven BFT (propose / prevote / precommit).
const BFTTopicName = "qsdm-bft"

// BFTGossipConfig bounds memory and spam on the BFT topic.
type BFTGossipConfig struct {
	MaxSeenEntries int
	SeenEntryTTL   time.Duration
	RateWindow     time.Duration
	MaxPerWindow   int
}

// DefaultBFTGossipConfig returns conservative defaults.
func DefaultBFTGossipConfig() BFTGossipConfig {
	return BFTGossipConfig{
		MaxSeenEntries: 50_000,
		SeenEntryTTL:   24 * time.Hour,
		RateWindow:     time.Minute,
		MaxPerWindow:   256,
	}
}

// BFTGossipStats is a snapshot of ingress counters (for Prometheus / ops).
type BFTGossipStats struct {
	IngressOK     uint64
	DedupeDropped uint64
	RateLimited   uint64
	RejectedWire  uint64
	ApplyErrors   uint64
}

// BFTGossipIngress validates inbound BFT gossip (decode envelope, dedupe, rate limits) and applies to executor.
type BFTGossipIngress struct {
	exec     *chain.BFTExecutor
	authExec *chain.BFTExecutor
	rep      *ReputationTracker

	mu   sync.Mutex
	gate *ingressGate // guarded by mu

	statIngressOK    atomic.Uint64
	statDedupe       atomic.Uint64
	statRateLimited  atomic.Uint64
	statRejectedWire atomic.Uint64
	statApplyErrors  atomic.Uint64
}

// Stats returns ingress counters since process start.
func (g *BFTGossipIngress) Stats() BFTGossipStats {
	if g == nil {
		return BFTGossipStats{}
	}
	return BFTGossipStats{
		IngressOK:     g.statIngressOK.Load(),
		DedupeDropped: g.statDedupe.Load(),
		RateLimited:   g.statRateLimited.Load(),
		RejectedWire:  g.statRejectedWire.Load(),
		ApplyErrors:   g.statApplyErrors.Load(),
	}
}

// NewBFTGossipIngress builds a BFT gossip handler. exec may be nil (validate + dedupe only).
func NewBFTGossipIngress(cfg BFTGossipConfig, exec *chain.BFTExecutor) *BFTGossipIngress {
	if cfg.MaxSeenEntries <= 0 {
		cfg.MaxSeenEntries = 50_000
	}
	if cfg.SeenEntryTTL <= 0 {
		cfg.SeenEntryTTL = 24 * time.Hour
	}
	if cfg.RateWindow <= 0 {
		cfg.RateWindow = time.Minute
	}
	if cfg.MaxPerWindow <= 0 {
		cfg.MaxPerWindow = 256
	}
	return &BFTGossipIngress{
		exec:     exec,
		authExec: exec,
		gate:     newIngressGate(cfg.MaxSeenEntries, cfg.SeenEntryTTL, cfg.RateWindow, cfg.MaxPerWindow),
	}
}

// SetAuthenticationExecutor installs signature validation for receive-only
// relays. It does not cause the executor to apply messages to consensus.
func (g *BFTGossipIngress) SetAuthenticationExecutor(exec *chain.BFTExecutor) {
	if g == nil {
		return
	}
	g.authExec = exec
}

// SetReputationTracker optionally penalizes peers who relay provable BFT equivocation payloads.
func (g *BFTGossipIngress) SetReputationTracker(rt *ReputationTracker) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rep = rt
}

// HandlePeerMessage validates a raw GossipSub payload and forwards it to the executor.
func (g *BFTGossipIngress) HandlePeerMessage(peerID string, payload []byte) error {
	// Refuse banned peers up front. This ingress already penalizes provable
	// equivocation via RecordEvent, but nothing consulted the resulting ban,
	// so an equivocating peer kept getting its consensus messages applied.
	g.mu.Lock()
	rep := g.rep
	g.mu.Unlock()
	if rep != nil && rep.IsBanned(peerID) {
		g.statRejectedWire.Add(1)
		return fmt.Errorf("bft gossip refused: peer %s is banned", peerID)
	}

	var env chain.BFTWireEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		g.statRejectedWire.Add(1)
		return fmt.Errorf("bft gossip decode: %w", err)
	}
	if env.Kind == "" || len(env.Payload) == 0 {
		g.statRejectedWire.Add(1)
		return fmt.Errorf("bft gossip empty kind or payload")
	}
	switch env.Kind {
	case chain.BFTWirePropose, chain.BFTWirePrevote, chain.BFTWirePrecommit:
	default:
		g.statRejectedWire.Add(1)
		return fmt.Errorf("bft gossip unknown kind %q", env.Kind)
	}

	sum := sha256.Sum256(payload)
	id := env.Kind + ":" + hex.EncodeToString(sum[:])
	now := time.Now()

	g.mu.Lock()
	if g.gate.handled(id, now) {
		g.mu.Unlock()
		g.statDedupe.Add(1)
		return fmt.Errorf("duplicate bft gossip")
	}
	if !g.gate.allow(peerID, now) {
		g.mu.Unlock()
		g.statRateLimited.Add(1)
		return fmt.Errorf("bft gossip rate limited for peer %s", peerID)
	}
	g.gate.mark(id, now)
	g.mu.Unlock()

	if g.exec != nil {
		g.exec.SetLastInboundBFTGossipPeer(peerID)
		if err := g.exec.ApplyInbound(payload); err != nil {
			g.statApplyErrors.Add(1)
			g.mu.Lock()
			rep := g.rep
			g.mu.Unlock()
			if rep != nil && errors.Is(err, chain.ErrBFTEquivocation) {
				rep.RecordEvent(peerID, EventProtocolViolation, 0)
			}
			return err
		}
	} else if g.authExec != nil {
		if err := g.authExec.ValidateInboundAuthentication(payload); err != nil {
			g.statApplyErrors.Add(1)
			return err
		}
	}
	g.statIngressOK.Add(1)
	return nil
}
