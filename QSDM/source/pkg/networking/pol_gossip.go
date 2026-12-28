package networking

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
)

const (
	polKindPrevoteLock      = "prevote_lock"
	polKindRoundCertificate = "round_certificate"
)

// polGossipWire is the GossipSub envelope for prevote-lock proofs and round certificates.
type polGossipWire struct {
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// PolGossipConfig bounds memory and spam on the POL topic.
type PolGossipConfig struct {
	MaxSeenEntries int
	SeenEntryTTL   time.Duration
	RateWindow     time.Duration
	MaxPerWindow   int
}

// DefaultPolGossipConfig returns conservative defaults.
func DefaultPolGossipConfig() PolGossipConfig {
	return PolGossipConfig{
		MaxSeenEntries: 50_000,
		SeenEntryTTL:   24 * time.Hour,
		RateWindow:     time.Minute,
		MaxPerWindow:   128,
	}
}

// PolGossipIngress validates inbound POL / round-certificate gossip (decode, dedupe, rate limits).
type PolGossipIngress struct {
	follower *chain.PolFollower
	mu       sync.Mutex
	rep      *ReputationTracker
	gate     *ingressGate // guarded by mu
}

// NewPolGossipIngress builds a POL gossip handler. follower may be nil (receive-only validate + dedupe).
func NewPolGossipIngress(cfg PolGossipConfig, follower *chain.PolFollower) *PolGossipIngress {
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
		cfg.MaxPerWindow = 128
	}
	return &PolGossipIngress{
		follower: follower,
		gate:     newIngressGate(cfg.MaxSeenEntries, cfg.SeenEntryTTL, cfg.RateWindow, cfg.MaxPerWindow),
	}
}

// SetReputationTracker attaches the tracker whose bans this ingress honours.
//
// Unlike the tx, BFT and evidence ingresses, this one had no tracker field at
// all, so it could not refuse a banned peer even in principle. Added as a
// setter rather than a constructor argument to match SetReputationTracker on
// BFTGossipIngress and leave existing callers compiling.
func (p *PolGossipIngress) SetReputationTracker(rt *ReputationTracker) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rep = rt
}

// HandlePeerMessage enforces dedupe and rate limits, then decodes and verifies
// a POL gossip envelope.
//
// The cheap checks come first: a copy of a message that was accepted, and any
// message over the author's quota, is refused before a signature is verified.
// A message is remembered only after it was accepted, so one this node could
// not use yet is not lost when it comes again.
//
// Unlike TxGossipIngress.TryConsumeGossip, refusing before the decode is
// correct here: this ingress is reached only from PolP2PRelay's own read loop
// (pol_relay.go:63), which is subscribed to the POL topic alone, so every
// payload arriving is meant to be POL gossip. There is no cross-topic traffic
// to mis-penalise.
func (p *PolGossipIngress) HandlePeerMessage(peerID string, payload []byte) error {
	p.mu.Lock()
	rep := p.rep
	p.mu.Unlock()
	if rep != nil && rep.IsBanned(peerID) {
		return fmt.Errorf("pol gossip refused: peer %s is banned", peerID)
	}

	sum := sha256.Sum256(payload)
	id := hex.EncodeToString(sum[:])
	now := time.Now()
	p.mu.Lock()
	dup := p.gate.handled(id, now)
	allowed := dup || p.gate.allow(peerID, now)
	p.mu.Unlock()
	if dup {
		return fmt.Errorf("duplicate pol gossip")
	}
	if !allowed {
		return fmt.Errorf("pol gossip rate limited for peer %s", peerID)
	}

	var wire polGossipWire
	if err := json.Unmarshal(payload, &wire); err != nil {
		return fmt.Errorf("pol gossip decode: %w", err)
	}
	if len(wire.Payload) == 0 {
		return fmt.Errorf("pol gossip empty payload")
	}
	switch wire.Kind {
	case polKindPrevoteLock:
		pl, err := chain.DecodePrevoteLockProof(wire.Payload)
		if err != nil || pl == nil {
			return fmt.Errorf("pol gossip prevote_lock payload: %w", err)
		}
		if pl.Height == 0 || pl.LockedBlockHash == "" {
			return fmt.Errorf("pol gossip prevote_lock invalid fields")
		}
		// The follower verifies the signature itself: once is enough.
		if p.follower != nil {
			if err := p.follower.IngestPrevoteLockProof(pl); err != nil {
				return err
			}
		} else if err := chain.VerifyPrevoteLockProof(pl); err != nil {
			return fmt.Errorf("pol gossip prevote_lock authentication: %w", err)
		}
	case polKindRoundCertificate:
		var cert chain.RoundCertificate
		if err := json.Unmarshal(wire.Payload, &cert); err != nil {
			return fmt.Errorf("pol gossip round_certificate payload: %w", err)
		}
		if cert.Height == 0 || cert.CommitDigest == "" {
			return fmt.Errorf("pol gossip round_certificate invalid fields")
		}
		// The follower verifies the signature itself: once is enough.
		if p.follower != nil {
			if err := p.follower.IngestRoundCertificate(&cert); err != nil {
				return err
			}
		} else if err := chain.VerifyRoundCertificate(&cert); err != nil {
			return fmt.Errorf("pol gossip round_certificate authentication: %w", err)
		}
	default:
		return fmt.Errorf("pol gossip unknown kind %q", wire.Kind)
	}

	p.mu.Lock()
	p.gate.mark(id, now)
	p.mu.Unlock()
	return nil
}
