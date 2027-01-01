package networking

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/crypto"
)

// scanGate is the plain rule: look at everything, every time.
type scanGate struct {
	ttl, window time.Duration
	maxSeen     int
	maxPerPeer  int
	seen        map[string]time.Time
	peers       map[string][]time.Time
}

func (g *scanGate) handled(id string, now time.Time) bool {
	for k, at := range g.seen {
		if now.Sub(at) > g.ttl {
			delete(g.seen, k)
		}
	}
	_, ok := g.seen[id]
	return ok
}

func (g *scanGate) mark(id string, now time.Time) {
	if _, ok := g.seen[id]; ok {
		return
	}
	g.seen[id] = now
	for len(g.seen) > g.maxSeen {
		oldest := ""
		for k, at := range g.seen {
			if oldest == "" || at.Before(g.seen[oldest]) {
				oldest = k
			}
		}
		delete(g.seen, oldest)
	}
}

func (g *scanGate) allow(peer string, now time.Time) bool {
	var kept []time.Time
	for _, at := range g.peers[peer] {
		if now.Sub(at) <= g.window {
			kept = append(kept, at)
		}
	}
	ok := len(kept) < g.maxPerPeer
	if ok {
		kept = append(kept, now)
	}
	g.peers[peer] = kept
	return ok
}

func TestIngressGateMatchesThePlainRule(t *testing.T) {
	rng := rand.New(rand.NewSource(20261226))
	for round := 0; round < 6; round++ {
		maxSeen, perPeer := 1+rng.Intn(1500), 1+rng.Intn(12)
		ttl, window := time.Duration(1+rng.Intn(900))*time.Second, time.Duration(1+rng.Intn(60))*time.Second
		g := newIngressGate(maxSeen, ttl, window, perPeer)
		ref := &scanGate{ttl: ttl, window: window, maxSeen: maxSeen, maxPerPeer: perPeer, seen: map[string]time.Time{}, peers: map[string][]time.Time{}}
		now, high := time.Unix(1_800_000_000, 0), 0
		for i := 0; i < 6000; i++ {
			now = now.Add(time.Duration(1+rng.Intn(1500)) * time.Millisecond)
			if rng.Intn(1500) == 0 {
				now = now.Add(ttl) // a quiet time
			}
			id, peer := fmt.Sprint("m", rng.Intn(4000)), fmt.Sprint("p", rng.Intn(5))
			a, b := g.handled(id, now), ref.handled(id, now)
			if a != b {
				t.Fatalf("round %d step %d: handled = %v, the plain rule says %v", round, i, a, b)
			}
			if a {
				continue
			}
			if a, b := g.allow(peer, now), ref.allow(peer, now); a != b {
				t.Fatalf("round %d step %d: allow = %v, the plain rule says %v", round, i, a, b)
			}
			g.mark(id, now)
			ref.mark(id, now)
			if len(g.seen) != len(ref.seen) || len(g.order)-g.head != len(g.seen) {
				t.Fatalf("round %d step %d: %d seen, %d in order, the plain rule has %d", round, i, len(g.seen), len(g.order)-g.head, len(ref.seen))
			}
			high = max(high, len(g.order))
		}
		if high > 2*maxSeen+2048 {
			t.Fatalf("round %d: the order list grew to %d entries for at most %d seen", round, high, maxSeen)
		}
	}
}

func TestIngressGateForgetsQuietAuthors(t *testing.T) {
	g := newIngressGate(10, time.Hour, time.Minute, 5)
	now := time.Unix(1_800_000_000, 0)
	for i := 0; i < 1000; i++ {
		g.allow(fmt.Sprint("p", i), now)
	}
	g.allow("last", now.Add(2*time.Minute))
	if len(g.peers) != 1 {
		t.Fatalf("%d authors remembered, want 1", len(g.peers))
	}
}

// A refused copy must not cost more because the handler remembers more.
func TestIngressGateCostDoesNotGrowWithTheList(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cost := func(n int) time.Duration {
		g := newIngressGate(50_000, 24*time.Hour, time.Minute, 256)
		for i := 0; i < n; i++ {
			g.mark(fmt.Sprint(i), now)
		}
		t0 := time.Now()
		for i := 0; i < 20_000; i++ {
			g.handled("0", now)
			g.allow("p", now)
		}
		return time.Since(t0)
	}
	// 20,000 scans of 50,000 entries took about 10 s; without scans it is
	// milliseconds, so the limit is far from both.
	if d := cost(50_000); d > 2*time.Second {
		t.Fatalf("20,000 refused copies with a full list took %v", d)
	}
}

func polCertBody(t *testing.T, height uint64, digest string) []byte {
	t.Helper()
	inner, err := json.Marshal(chain.RoundCertificate{Height: height, Proposer: "p", BlockHash: "b", CommitDigest: digest, ValidatorSet: []string{"a"}, CommitCount: 1})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(polGossipWire{Kind: polKindRoundCertificate, Payload: inner})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// The quota also bounds messages that fail their signature check, and it is
// looked at before that check.
func TestPolGossipIngress_QuotaComesBeforeVerification(t *testing.T) {
	chain.SetRequireSignedCertificates(true)
	chain.SetSignedCertificateActivationHeight(5)
	t.Cleanup(func() {
		chain.SetRequireSignedCertificates(false)
		chain.SetSignedCertificateActivationHeight(0)
	})
	cfg := DefaultPolGossipConfig()
	ing := NewPolGossipIngress(cfg, nil)
	for i := 0; i < cfg.MaxPerWindow+20; i++ {
		err := ing.HandlePeerMessage("peer", polCertBody(t, 5, fmt.Sprint("digest-", i)))
		want := "authentication"
		if i >= cfg.MaxPerWindow {
			want = "rate limited"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("message %d: %v, want %q", i, err, want)
		}
	}
	if err := ing.HandlePeerMessage("other", polCertBody(t, 4, "digest")); err != nil {
		t.Fatalf("another author's quota was used up: %v", err)
	}
}

// A message that was refused is not remembered: it is judged again.
func TestPolGossipIngress_RefusedMessageIsNotRemembered(t *testing.T) {
	chain.SetRequireSignedCertificates(true)
	chain.SetSignedCertificateActivationHeight(5)
	t.Cleanup(func() {
		chain.SetRequireSignedCertificates(false)
		chain.SetSignedCertificateActivationHeight(0)
	})
	ing := NewPolGossipIngress(DefaultPolGossipConfig(), nil)
	body := polCertBody(t, 5, "digest")
	if err := ing.HandlePeerMessage("peer", body); err == nil {
		t.Fatal("an unsigned certificate passed")
	}
	chain.SetSignedCertificateActivationHeight(100)
	if err := ing.HandlePeerMessage("peer", body); err != nil {
		t.Fatalf("the same message, now valid: %v", err)
	}
	if err := ing.HandlePeerMessage("peer", body); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("a copy: %v", err)
	}
}

// Forged evidence for an offence cannot take the place of the genuine proof,
// and copies of a handled proof are refused as copies.
func TestEvidenceGossip_ForgedCopyDoesNotBlockTheGenuineProof(t *testing.T) {
	em, _ := chainEvidenceManager(t)
	eg := NewEvidenceGossipIngress(em, NewReputationTracker(DefaultReputationConfig()), DefaultEvidenceGossipConfig())
	signer := crypto.NewDilithium()
	if signer == nil {
		t.Skip("no signer in this build")
	}
	addr := chain.BFTValidatorAddress(signer.GetPublicKey())
	genuine := chain.ConsensusEvidence{Type: chain.EvidenceEquivocation, Validator: addr, Height: 9, Round: 1, BlockHashes: []string{"a", "b"},
		Proof: &chain.EquivocationProof{VoteA: signedGossipExhibit(t, signer, addr, 9, 1, "a"), VoteB: signedGossipExhibit(t, signer, addr, 9, 1, "b")}, Timestamp: time.Now()}
	forged := genuine
	p := *genuine.Proof
	p.VoteA.Auth.Signature = append([]byte(nil), p.VoteA.Auth.Signature...)
	p.VoteA.Auth.Signature[7] ^= 1
	forged.Proof = &p
	if chain.StableEvidenceID(forged) != chain.StableEvidenceID(genuine) {
		t.Fatal("the test needs a forged copy with the same id")
	}
	send := func(ev chain.ConsensusEvidence) error {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		return eg.HandlePeerMessage("peer", b)
	}
	if err := send(forged); err == nil || !strings.Contains(err.Error(), "refused from peer") {
		t.Fatalf("forged first: %v", err)
	}
	if err := send(genuine); err != nil && strings.Contains(err.Error(), "duplicate evidence gossip") {
		t.Fatalf("the forged copy took the genuine proof's place: %v", err)
	}
	if err := send(forged); err == nil || !strings.Contains(err.Error(), "duplicate evidence gossip") {
		t.Fatalf("a copy after the genuine proof: %v", err)
	}
}
