package networking

// An honest node re-publishes every transaction it admits (TxGossipRelay), and under StrictSign the author of that
// copy is the node itself. A second honest node that already holds the transaction refuses the copy ("nonce too
// low"), and that refusal says nothing about the re-publisher.
//
// The rule these tests hold: a refusal that depends only on the receiving node's own state (it already holds the
// transaction or another one at that nonce, the nonce is stale or beyond the future window, the sender is unknown
// here, the balance does not cover it, a pool or admission limit refused it) is not charged to the peer. What the
// author alone controls (the bytes decode, the family may be relayed, the signature verifies, the fee meets the
// floor, the fields are well formed) still is.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// stateRefusalFee is the production gossip fee floor (DefaultGossipValidationConfig().MinFee).
const stateRefusalFee = 0.000001

type stateRefusalNode struct {
	as   *chain.AccountStore
	pool *mempool.Mempool
	rep  *ReputationTracker
	ing  *TxGossipIngress
}

func newStateRefusalNode(t *testing.T, funded map[string]float64, poolCfg mempool.Config) *stateRefusalNode {
	t.Helper()
	as := chain.NewAccountStore()
	for addr, amount := range funded {
		as.Credit(addr, amount)
	}
	gv := chain.NewGossipValidator(chain.NewSigVerifier(), chain.NewTxValidator(as), chain.DefaultGossipValidationConfig())
	pool := mempool.New(poolCfg)
	rep := NewReputationTracker(DefaultReputationConfig())
	return &stateRefusalNode{as: as, pool: pool, rep: rep, ing: NewTxGossipIngress(gv, pool, rep)}
}

func (n *stateRefusalNode) invalidTxs(peerID string) int {
	rec, ok := n.rep.GetPeer(peerID)
	if !ok {
		return 0
	}
	return rec.InvalidTxs
}

func stateRefusalRaw(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, tx *mempool.Tx) []byte {
	t.Helper()
	raw, err := json.Marshal(sign(tx))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The live ingress path (TryConsumeGossip): the author's original reaches the node first, then the honest relay's
// re-published copy of the same transaction, 40 times over. The relay is never charged.
func TestTxGossip_RelayedCopyOfAdmittedTxIsNotCharged(t *testing.T) {
	gossipDedupeReset(t)
	sign, author := mldsaTxSigner(t)
	v := newStateRefusalNode(t, map[string]float64{author: 1}, mempool.DefaultConfig())
	const authorPeer, relayPeer = "author-peer", "honest-relay"

	const n = 40
	for i := 0; i < n; i++ {
		raw := stateRefusalRaw(t, sign, &mempool.Tx{
			ID: fmt.Sprintf("relay-copy-%d", i), Sender: author, Recipient: "bob",
			Amount: 0, Fee: stateRefusalFee, Nonce: uint64(i),
		})
		if !v.ing.TryConsumeGossip(authorPeer, raw) {
			t.Fatalf("tx %d: the original was not admitted", i)
		}
		v.ing.TryConsumeGossip(relayPeer, raw) // the relay's copy of what it admitted
		if v.pool.Size() != i+1 {
			t.Fatalf("tx %d: pool holds %d transactions, want %d (a copy must not be admitted twice)", i, v.pool.Size(), i+1)
		}
	}
	if v.rep.IsBanned(relayPeer) {
		t.Fatal("the honest relay was banned for re-publishing transactions the node had already admitted")
	}
	if got := v.invalidTxs(relayPeer); got != 0 {
		t.Fatalf("the honest relay was charged %d invalid transactions for copies of valid ones", got)
	}
	if got := v.rep.GetScore(relayPeer); got < DefaultReputationConfig().InitialScore {
		t.Fatalf("the honest relay's score fell to %v", got)
	}
	if rec, ok := v.rep.GetPeer(authorPeer); !ok || rec.ValidTxs != n || rec.Banned {
		t.Fatalf("the author's record is %+v (found %v), want %d valid transactions and no ban", rec, ok, n)
	}
}

// Every other refusal that depends only on the receiving node's state, sent by a peer that admitted the transaction
// in its own view. None of them may be charged, and none may admit the transaction.
func TestTxGossip_StateRefusalsAreNotCharged(t *testing.T) {
	const peerID = "honest-relay"
	cases := []struct {
		name  string
		setup func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte)
	}{
		{"copy arriving after the tx was sealed", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte) {
			n := newStateRefusalNode(t, map[string]float64{sender: 1}, mempool.DefaultConfig())
			tx := &mempool.Tx{ID: "sealed-1", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0}
			if err := n.as.ApplyTx(tx); err != nil { // the block that carried it, applied by the sync path
				t.Fatal(err)
			}
			return n, stateRefusalRaw(t, sign, tx)
		}},
		{"another transaction at the same nonce", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte) {
			n := newStateRefusalNode(t, map[string]float64{sender: 1}, mempool.DefaultConfig())
			first := stateRefusalRaw(t, sign, &mempool.Tx{ID: "conflict-a", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
			if !n.ing.TryConsumeGossip("author-peer", first) {
				t.Fatal("precondition: the first transaction was not admitted")
			}
			return n, stateRefusalRaw(t, sign, &mempool.Tx{ID: "conflict-b", Sender: sender, Recipient: "carol", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
		}},
		{"balance reserved here by another pending transaction", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte) {
			n := newStateRefusalNode(t, map[string]float64{sender: 1}, mempool.DefaultConfig())
			first := stateRefusalRaw(t, sign, &mempool.Tx{ID: "spend-a", Sender: sender, Recipient: "bob", Amount: 0.9, Fee: stateRefusalFee, Nonce: 0})
			if !n.ing.TryConsumeGossip("author-peer", first) {
				t.Fatal("precondition: the first transaction was not admitted")
			}
			return n, stateRefusalRaw(t, sign, &mempool.Tx{ID: "spend-b", Sender: sender, Recipient: "carol", Amount: 0.5, Fee: stateRefusalFee, Nonce: 1})
		}},
		{"pool full of higher fees", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte) {
			otherSign, other := mldsaTxSigner(t)
			n := newStateRefusalNode(t, map[string]float64{sender: 1, other: 1}, mempool.Config{MaxSize: 1, MaxTxAge: time.Hour, EvictInterval: time.Hour})
			rich := stateRefusalRaw(t, otherSign, &mempool.Tx{ID: "rich-fee", Sender: other, Recipient: "bob", Amount: 0.1, Fee: 0.5, Nonce: 0})
			if !n.ing.TryConsumeGossip("author-peer", rich) {
				t.Fatal("precondition: the high-fee transaction was not admitted")
			}
			return n, stateRefusalRaw(t, sign, &mempool.Tx{ID: "floor-fee", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
		}},
		{"nonce beyond this node's future window", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte) {
			n := newStateRefusalNode(t, map[string]float64{sender: 1}, mempool.DefaultConfig())
			far := chain.DefaultGossipValidationConfig().MaxFutureNonce + 1
			return n, stateRefusalRaw(t, sign, &mempool.Tx{ID: "far-nonce", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: far})
		}},
		{"sender not yet known here", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) (*stateRefusalNode, []byte) {
			n := newStateRefusalNode(t, nil, mempool.DefaultConfig())
			return n, stateRefusalRaw(t, sign, &mempool.Tx{ID: "unknown-sender", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gossipDedupeReset(t)
			sign, sender := mldsaTxSigner(t)
			n, raw := tc.setup(t, sign, sender)
			before := n.pool.Size()
			var stx chain.SignedTx
			if err := json.Unmarshal(raw, &stx); err != nil {
				t.Fatal(err)
			}
			verdict, err := n.ing.HandlePeerMessage(peerID, raw)
			if verdict == chain.GossipAccepted || err == nil {
				t.Fatalf("precondition: the node admitted it (verdict=%s err=%v)", verdict, err)
			}
			n.ing.TryConsumeGossip(peerID, raw) // the live path, once more
			if got := n.invalidTxs(peerID); got != 0 {
				t.Fatalf("a refusal that depends on this node's state was charged %d time(s): %v", got, err)
			}
			if n.pool.Size() != before {
				t.Fatalf("the refused transaction changed the pool: %d -> %d", before, n.pool.Size())
			}
		})
	}
}

// Controls: what the author alone controls is still charged, once per message.
func TestTxGossip_ContentFaultsAreStillCharged(t *testing.T) {
	const peerID = "faulty-author"
	cases := []struct {
		name string
		raw  func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte
	}{
		{"not a transaction", func(*testing.T, func(*mempool.Tx) *chain.SignedTx, string) []byte { return []byte("{broken") }},
		{"bad signature", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte {
			stx := sign(&mempool.Tx{ID: "bad-sig", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
			stx.Signature[0] ^= 0xff
			raw, _ := json.Marshal(stx)
			return raw
		}},
		// rc1120: a SignedTx without sig_version is a v1 signature (chain.ErrTxSigV1Retired), the author's choice.
		{"v1 signature (retired digest)", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte {
			stx := sign(&mempool.Tx{ID: "v1-sig", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
			stx.SigVersion = 0
			raw, _ := json.Marshal(stx)
			out := []byte(strings.Replace(string(raw), `,"sig_version":0`, "", 1))
			if len(out) == len(raw) {
				t.Fatalf("no sig_version field to remove: %s", raw)
			}
			return out
		}},
		{"fee below the floor", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte {
			return stateRefusalRaw(t, sign, &mempool.Tx{ID: "low-fee", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee / 2, Nonce: 0})
		}},
		{"family not relayed by gossip", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte {
			return stateRefusalRaw(t, sign, &mempool.Tx{ID: "family", Sender: sender, Recipient: "bob", Amount: 0.1, Fee: stateRefusalFee, Nonce: 0, ContractID: "qsdm/enroll/v1"})
		}},
		{"negative amount", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte {
			return stateRefusalRaw(t, sign, &mempool.Tx{ID: "negative", Sender: sender, Recipient: "bob", Amount: -1, Fee: stateRefusalFee, Nonce: 0})
		}},
		{"empty recipient", func(t *testing.T, sign func(*mempool.Tx) *chain.SignedTx, sender string) []byte {
			return stateRefusalRaw(t, sign, &mempool.Tx{ID: "no-recipient", Sender: sender, Amount: 0.1, Fee: stateRefusalFee, Nonce: 0})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gossipDedupeReset(t)
			sign, sender := mldsaTxSigner(t)
			n := newStateRefusalNode(t, map[string]float64{sender: 1}, mempool.DefaultConfig())
			if verdict, err := n.ing.HandlePeerMessage(peerID, tc.raw(t, sign, sender)); verdict != chain.GossipRejected || err == nil {
				t.Fatalf("expected a rejection, got verdict=%s err=%v", verdict, err)
			}
			if got := n.invalidTxs(peerID); got != 1 {
				t.Fatalf("a content fault was charged %d time(s), want 1", got)
			}
			if n.pool.Size() != 0 {
				t.Fatal("a faulty transaction entered the pool")
			}
		})
	}
}

// The enrollment-envelope path has the same relay: a second copy of an envelope the node already holds is not
// charged; a tampered envelope still is.
func TestTxGossip_RelayedEnrollmentCopyIsNotCharged(t *testing.T) {
	gossipDedupeReset(t)
	pool := mempool.New(mempool.DefaultConfig())
	rep := NewReputationTracker(DefaultReputationConfig())
	ing := NewTxGossipIngress(nil, pool, rep)
	raw := signedEnrollmentGossip(t, "enroll-relay-1")
	if verdict, err := ing.HandlePeerMessage("author-peer", raw); verdict != chain.GossipAccepted {
		t.Fatalf("precondition: enrollment not admitted: %s %v", verdict, err)
	}
	for i := 0; i < 40; i++ {
		ing.TryConsumeGossip("honest-relay", raw)
	}
	if rep.IsBanned("honest-relay") {
		t.Fatal("the honest relay was banned for copies of an admitted enrollment")
	}
	if rec, ok := rep.GetPeer("honest-relay"); ok && rec.InvalidTxs != 0 {
		t.Fatalf("the honest relay was charged %d invalid transactions", rec.InvalidTxs)
	}
	if pool.Size() != 1 {
		t.Fatalf("pool size %d, want 1", pool.Size())
	}

	var env map[string]any
	if err := json.Unmarshal(signedEnrollmentGossip(t, "enroll-relay-2"), &env); err != nil {
		t.Fatal(err)
	}
	env["nonce"] = 7 // breaks the signature
	tampered, _ := json.Marshal(env)
	if verdict, _ := ing.HandlePeerMessage("faulty-author", tampered); verdict != chain.GossipRejected {
		t.Fatalf("tampered enrollment verdict %s", verdict)
	}
	if rec, ok := rep.GetPeer("faulty-author"); !ok || rec.InvalidTxs != 1 {
		t.Fatalf("a tampered enrollment must still be charged once: %+v (found %v)", rec, ok)
	}
}

// End to end on the production stack: three nodes built by SetupLibP2PWithOptions (StrictSign, the gossip guard,
// the connection gater with SetReputationGate, the real read loop and gossipAttribution), in private mode on
// loopback so that nothing else can join. Node A is connected only to the honest follower F, and F to the honest
// follower V; F and V run the tx ingress and the relay exactly as cmd/qsdm wires the follower role. A publishes
// valid transactions. Neither follower charges the other for a re-published copy, both admit every transaction
// and the F-V link stays up.
func TestLiveTxGossip_HonestRelaysNotBannedForCopies(t *testing.T) {
	if testing.Short() {
		t.Skip("multi-host libp2p gossip test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	gossipDedupeReset(t)
	logger := logging.NewSilentLogger()
	dir := t.TempDir()

	keyID := func(name string) (string, string) {
		p := filepath.Join(dir, name)
		priv, err := loadOrCreateHostKey(p)
		if err != nil {
			t.Fatal(err)
		}
		id, err := peer.IDFromPrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		return p, id.String()
	}
	aKey, aID := keyID("author_host_key")
	fKey, fID := keyID("follower_f_host_key")
	vKey, vID := keyID("follower_v_host_key")
	setup := func(key string, allowed ...string) *Network {
		n, err := SetupLibP2PWithOptions(ctx, logger, SetupOptions{BindAddress: "127.0.0.1", HostKeyPath: key, AllowedPeers: allowed})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		return n
	}
	netA := setup(aKey, fID)
	netF := setup(fKey, aID, vID)
	netV := setup(vKey, fID)

	sign, author := mldsaTxSigner(t)
	type follower struct {
		pool *mempool.Mempool
		rep  *ReputationTracker
	}
	wire := func(n *Network) follower {
		as := chain.NewAccountStore()
		as.Credit(author, 1)
		pool := mempool.New(mempool.DefaultConfig())
		rep := NewReputationTracker(DefaultReputationConfig())
		n.SetReputationGate(rep)
		ing := NewTxGossipIngress(chain.NewGossipValidator(chain.NewSigVerifier(), chain.NewTxValidator(as), chain.DefaultGossipValidationConfig()), pool, rep)
		ing.SetTxGossipRelay(NewTxGossipRelay(n.Broadcast, DefaultTxGossipRelayConfig()))
		n.SetTxGossipIngress(ing)
		return follower{pool: pool, rep: rep}
	}
	f, v := wire(netF), wire(netV)

	if err := netF.Host.Connect(ctx, peer.AddrInfo{ID: netV.Host.ID(), Addrs: netV.Host.Addrs()}); err != nil {
		t.Fatalf("F -> V: %v", err)
	}
	if err := netA.Host.Connect(ctx, peer.AddrInfo{ID: netF.Host.ID(), Addrs: netF.Host.Addrs()}); err != nil {
		t.Fatalf("A -> F: %v", err)
	}
	inTopic := func(n *Network, p peer.ID) bool {
		for _, q := range n.PubSub.ListPeers(TxTopicName) {
			if q == p {
				return true
			}
		}
		return false
	}
	meshDeadline := time.Now().Add(20 * time.Second)
	for !(inTopic(netF, netA.Host.ID()) && inTopic(netF, netV.Host.ID()) && inTopic(netV, netF.Host.ID()) && inTopic(netA, netF.Host.ID())) {
		if time.Now().After(meshDeadline) {
			t.Fatal("the tx topic did not form between A, F and V")
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond) // a GossipSub heartbeat grafts the mesh

	const n = 40
	for i := 0; i < n; i++ {
		raw := stateRefusalRaw(t, sign, &mempool.Tx{
			ID: fmt.Sprintf("relay-live-%d", i), Sender: author, Recipient: "bob",
			Amount: 0, Fee: stateRefusalFee, Nonce: uint64(i),
		})
		if err := netA.Broadcast(raw); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
		time.Sleep(60 * time.Millisecond)
	}

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if f.pool.Size() == n && v.pool.Size() == n {
			break
		}
		if v.rep.IsBanned(fID) || f.rep.IsBanned(vID) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(time.Second) // late copies

	invalid := func(rep *ReputationTracker, id string) int {
		rec, ok := rep.GetPeer(id)
		if !ok {
			return 0
		}
		return rec.InvalidTxs
	}
	if v.rep.IsBanned(fID) || f.rep.IsBanned(vID) {
		t.Fatalf("an honest follower banned the other for relaying valid transactions (V bans F: %v, F bans V: %v; V charged F %d, F charged V %d)",
			v.rep.IsBanned(fID), f.rep.IsBanned(vID), invalid(v.rep, fID), invalid(f.rep, vID))
	}
	if a, b := invalid(v.rep, fID), invalid(f.rep, vID); a != 0 || b != 0 {
		t.Fatalf("honest followers charged each other for copies of valid transactions: V->F %d, F->V %d", a, b)
	}
	if f.pool.Size() != n || v.pool.Size() != n {
		t.Fatalf("pools hold F %d, V %d of %d transactions", f.pool.Size(), v.pool.Size(), n)
	}
	if netV.Host.Network().Connectedness(netF.Host.ID()) != network.Connected {
		t.Fatal("the F-V link is down")
	}
	if rec, ok := f.rep.GetPeer(aID); !ok || rec.ValidTxs == 0 {
		t.Fatalf("F did not credit the author's transactions to the author: %+v (found %v)", rec, ok)
	}
}
