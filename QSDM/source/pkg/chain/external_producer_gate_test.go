package chain

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/crypto"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
)

// Which external blocks an append-only follower accepts. Every external block
// reaches TryAppendExternalBlock: block gossip, BFT commit and HTTP chain sync.
// A follower must know whose blocks it appends: with no producer transition
// and an empty authorized_block_producers the qsdm binary refuses to start it
// (cmd/qsdm external_producer_gate.go). These tests pin what the
// configurations in use do:
//
//   - the published full-node configuration (fullnode-core.toml, with the
//     block-maker schedule the installer takes from qsdm.tech/fullnode.html)
//     refuses every block that is not signed by the producer its schedule
//     names for that height, whatever require_signed_votes says;
//   - the release's own version 1 table, without the newer schedule, stops at
//     the first block of an unknown maker instead of accepting it;
//   - a pinned authorized_block_producers list accepts only blocks signed by a
//     listed producer (an unsigned block's ProducerID is just a string).

const (
	gateAlice    = "alice"
	gateOutsider = "outsider"
	gateFunds    = 1000.0
)

// gateEpochStarts is the shape of the public schedule (482,566 / 659,977 /
// 1,095,602 / 1,095,785): unsigned history below the first epoch, then four
// producers, each hand-over pinned by the hash of the block before it.
var gateEpochStarts = []uint64{1, 3, 5, 7}

const gateChainTip = 8 // the last block of the fixture, in the fourth epoch

type gateChain struct {
	keys   []*crypto.Dilithium // the epoch producers, oldest first
	addrs  []string
	blocks []*Block // 0..gateChainTip, genesis unsigned
	nonce  uint64   // alice's next nonce after the fixture
}

func gateGenesisState() *AccountStore {
	as := NewAccountStore()
	as.Credit(gateAlice, gateFunds)
	return as
}

// newGateChain builds the honest chain: one 1-CELL transfer per block, each
// block signed by the producer of its epoch.
func newGateChain(t *testing.T) *gateChain {
	t.Helper()
	c := &gateChain{}
	for range gateEpochStarts {
		k, a := newBFTKey(t)
		c.keys = append(c.keys, k)
		c.addrs = append(c.addrs, a)
	}
	state := gateGenesisState()
	for h := uint64(0); h <= gateChainTip; h++ {
		b := &Block{Height: h, Timestamp: time.Unix(1700000000+int64(h), 0), ProducerID: "legacy-peer"}
		if h > 0 {
			b.PrevHash = c.blocks[h-1].Hash
			tx := &mempool.Tx{ID: fmt.Sprintf("gate-%d", h), Sender: gateAlice, Recipient: "bob", Amount: 1, Nonce: c.nonce}
			if err := state.ApplyTx(tx); err != nil {
				t.Fatal(err)
			}
			c.nonce++
			b.Transactions = []*mempool.Tx{tx}
		}
		b.StateRoot = state.StateRoot()
		b.Hash = computeBlockHash(b)
		if h > 0 {
			if err := SignBlock(b, c.keys[c.epochAt(h)]); err != nil {
				t.Fatal(err)
			}
		}
		c.blocks = append(c.blocks, b)
	}
	return c
}

func (c *gateChain) epochAt(h uint64) int {
	i := 0
	for j, from := range gateEpochStarts {
		if h >= from {
			i = j
		}
	}
	return i
}

func gatePrefixPin() (int64, string) {
	return 1, fmt.Sprintf("%x", sha256.Sum256([]byte("gate prefix")))
}

// scheduleV2 is the full schedule, as qsdm.tech/fullnode.html publishes it.
func (c *gateChain) scheduleV2() *producerpolicy.Transition {
	n, sum := gatePrefixPin()
	p := &producerpolicy.Transition{Version: 2, HistoricalPrefixBytes: n, HistoricalPrefixSHA256: sum}
	for i, from := range gateEpochStarts {
		e := producerpolicy.Epoch{FromHeight: from, ProducerID: c.addrs[i]}
		if i > 0 {
			e.CheckpointHash = c.blocks[from-1].Hash
		}
		p.Epochs = append(p.Epochs, e)
	}
	return p
}

// scheduleV1 is the version 1 table of the release's fullnode-core.toml: the
// first two producers only.
func (c *gateChain) scheduleV1() *producerpolicy.Transition {
	n, sum := gatePrefixPin()
	return &producerpolicy.Transition{Version: 1,
		CheckpointHeight: gateEpochStarts[1] - 1, CheckpointHash: c.blocks[gateEpochStarts[1]-1].Hash,
		HistoricalSignatureHeight: gateEpochStarts[0], HistoricalProducer: c.addrs[0],
		ReplacementProducer: c.addrs[1], EffectiveHeight: gateEpochStarts[1],
		HistoricalPrefixBytes: n, HistoricalPrefixSHA256: sum}
}

func gateFollower(t *testing.T) (*BlockProducer, *AccountStore) {
	t.Helper()
	as := gateGenesisState()
	pool := mempool.New(mempool.DefaultConfig())
	t.Cleanup(pool.Stop)
	return NewBlockProducer(pool, as, DefaultProducerConfig()), as
}

// withSignedBlockFlags sets the process-wide signed-block policy for one test.
func withSignedBlockFlags(t *testing.T, require bool, activation uint64) {
	t.Helper()
	oldRequire, oldActivation := RequireSignedBlocks(), SignedBlockActivationHeight()
	SetRequireSignedBlocks(require)
	SetSignedBlockActivationHeight(activation)
	t.Cleanup(func() {
		SetRequireSignedBlocks(oldRequire)
		SetSignedBlockActivationHeight(oldActivation)
	})
}

func gateBalance(as *AccountStore, addr string) float64 {
	if a, ok := as.Get(addr); ok {
		return a.Balance
	}
	return 0
}

// next builds the block after parent that sends amount of alice's CELL to
// recipient: valid in every respect but who made it. Block replay does not
// check transaction signatures, so only the producer gate stands between such
// a block and alice's funds.
func (c *gateChain) next(t *testing.T, live *AccountStore, parent *Block, recipient string, amount float64, producerID string, signer BFTSigner) *Block {
	t.Helper()
	nonce := uint64(0)
	if a, ok := live.Get(gateAlice); ok {
		nonce = a.Nonce
	}
	tx := &mempool.Tx{ID: fmt.Sprintf("send-%s-%d", recipient, parent.Height+1), Sender: gateAlice, Recipient: recipient, Amount: amount, Nonce: nonce}
	spec := live.Clone()
	if err := spec.ApplyTx(tx); err != nil {
		t.Fatal(err)
	}
	b := &Block{Height: parent.Height + 1, PrevHash: parent.Hash, Timestamp: parent.Timestamp.Add(time.Second),
		Transactions: []*mempool.Tx{tx}, StateRoot: spec.StateRoot(), ProducerID: producerID}
	b.Hash = computeBlockHash(b)
	if signer != nil {
		if err := SignBlock(b, signer); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// unauthorizedBlocks are blocks made at the tip without the current
// producer's private key, and what a follower must answer.
func (c *gateChain) unauthorizedBlocks(t *testing.T, live *AccountStore) []struct {
	name string
	blk  *Block
	want error
} {
	t.Helper()
	tip := c.blocks[gateChainTip]
	current := len(c.keys) - 1
	outsider, _ := newBFTKey(t)

	claimsCurrentOutsiderKey := c.next(t, live, tip, gateOutsider, 250, c.addrs[current], nil)
	auth, err := signAuth(outsider, blockSigDigest(claimsCurrentOutsiderKey))
	if err != nil {
		t.Fatal(err)
	}
	claimsCurrentOutsiderKey.ProducerAuth = auth

	claimsCurrentBadSignature := c.next(t, live, tip, gateOutsider, 250, c.addrs[current], nil)
	claimsCurrentBadSignature.ProducerAuth = BFTWireAuth{PublicKey: c.keys[current].GetPublicKey(), Signature: auth.Signature}

	altered := c.next(t, live, tip, "bob", 1, "", c.keys[current])
	altered.Transactions[0].Recipient = gateOutsider
	altered.Transactions[0].Amount = 250
	spec := live.Clone()
	if err := spec.ApplyTx(altered.Transactions[0]); err != nil {
		t.Fatal(err)
	}
	altered.StateRoot = spec.StateRoot()
	altered.Hash = computeBlockHash(altered)

	return []struct {
		name string
		blk  *Block
		want error
	}{
		{"unsigned", c.next(t, live, tip, gateOutsider, 250, "", nil), ErrBlockUnsigned},
		{"unsigned, names the current producer", c.next(t, live, tip, gateOutsider, 250, c.addrs[current], nil), ErrBlockUnsigned},
		{"signed by a key nobody pinned", c.next(t, live, tip, gateOutsider, 250, "", outsider), ErrExternalProducerNotAuthorized},
		{"signed by an earlier producer", c.next(t, live, tip, gateOutsider, 250, "", c.keys[1]), ErrExternalProducerNotAuthorized},
		{"names the current producer, another key", claimsCurrentOutsiderKey, ErrBlockBadSignature},
		{"current producer's public key, another key's signature", claimsCurrentBadSignature, ErrBlockBadSignature},
		{"current producer's block altered after signing", altered, ErrBlockBadSignature},
	}
}

// The configuration the published full-node release runs: the installer's
// core.toml carries the block-maker schedule from qsdm.tech/fullnode.html and
// pins its last producer in authorized_block_producers. With the signed-block
// flag off (the compiled default) and on (the live 827,000 setting, here 5),
// every unauthorized block is refused before it touches state, and the real
// producer's next block is accepted.
func TestExternalGate_PublishedScheduleRejectsUnauthorizedBlocks(t *testing.T) {
	for _, flags := range []struct {
		name       string
		require    bool
		activation uint64
	}{{"signed-block flag off", false, 0}, {"signed-block flag on from 5", true, 5}} {
		t.Run(flags.name, func(t *testing.T) {
			withSignedBlockFlags(t, flags.require, flags.activation)
			c := newGateChain(t)
			bp, live := gateFollower(t)
			bp.SetAuthorizedBlockProducers([]string{c.addrs[len(c.addrs)-1]})
			if err := bp.SetProducerTransition(c.scheduleV2()); err != nil {
				t.Fatal(err)
			}
			for _, b := range c.blocks {
				if err := bp.TryAppendExternalBlock(b); err != nil {
					t.Fatalf("honest block %d: %v", b.Height, err)
				}
			}
			aliceBefore := gateBalance(live, gateAlice)
			if aliceBefore != gateFunds-gateChainTip {
				t.Fatalf("fixture: alice has %v", aliceBefore)
			}
			for _, tc := range c.unauthorizedBlocks(t, live) {
				err := bp.TryAppendExternalBlock(tc.blk)
				if !errors.Is(err, tc.want) {
					t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
				}
				if bp.ChainHeight() != gateChainTip || gateBalance(live, gateAlice) != aliceBefore || gateBalance(live, gateOutsider) != 0 {
					t.Fatalf("%s: state moved: tip %d, alice %v, outsider %v", tc.name, bp.ChainHeight(), gateBalance(live, gateAlice), gateBalance(live, gateOutsider))
				}
			}
			honest := c.next(t, live, c.blocks[gateChainTip], "bob", 1, "", c.keys[len(c.keys)-1])
			if err := bp.TryAppendExternalBlock(honest); err != nil {
				t.Fatalf("the current producer's block: %v", err)
			}
			if bp.ChainHeight() != gateChainTip+1 {
				t.Fatalf("tip %d after the honest block", bp.ChainHeight())
			}
		})
	}
}

// The release's fullnode-core.toml alone (its version 1 table, without the
// newer schedule from the page): the node follows the first two producers and
// then stops at the third producer's first block. It refuses that block and an
// outsider's block alike; it never accepts a maker its schedule does not name.
func TestExternalGate_ReleaseScheduleStopsAtUnknownMaker(t *testing.T) {
	withSignedBlockFlags(t, true, 5)
	c := newGateChain(t)
	bp, live := gateFollower(t)
	bp.SetAuthorizedBlockProducers([]string{c.addrs[1]})
	if err := bp.SetProducerTransition(c.scheduleV1()); err != nil {
		t.Fatal(err)
	}
	stop := gateEpochStarts[2]
	for _, b := range c.blocks[:stop] {
		if err := bp.TryAppendExternalBlock(b); err != nil {
			t.Fatalf("block %d: %v", b.Height, err)
		}
	}
	outsider, _ := newBFTKey(t)
	for name, b := range map[string]*Block{
		"the third producer's real block": c.blocks[stop],
		"an outsider's block":             c.next(t, live, c.blocks[stop-1], gateOutsider, 250, "", outsider),
	} {
		if err := bp.TryAppendExternalBlock(b); !errors.Is(err, ErrExternalProducerNotAuthorized) {
			t.Fatalf("%s: got %v, want ErrExternalProducerNotAuthorized", name, err)
		}
	}
	if bp.ChainHeight() != stop-1 || gateBalance(live, gateOutsider) != 0 {
		t.Fatalf("tip %d, outsider %v", bp.ChainHeight(), gateBalance(live, gateOutsider))
	}
}

// A pinned authorized_block_producers list without a producer transition. An
// unsigned block's ProducerID is an unauthenticated string, so the list must
// demand a signature at every height, whatever require_signed_votes says.
func TestExternalGate_PinnedAllowlistRequiresSignature(t *testing.T) {
	for _, flags := range []struct {
		name       string
		require    bool
		activation uint64
	}{{"signed-block flag off", false, 0}, {"signed-block flag on from 100", true, 100}} {
		t.Run(flags.name, func(t *testing.T) {
			withSignedBlockFlags(t, flags.require, flags.activation)
			c := newGateChain(t)
			bp, live := gateFollower(t)
			producer := c.keys[0]
			bp.SetAuthorizedBlockProducers([]string{c.addrs[0]})
			// A parent at height 2^64-1 with no hash makes next build height 0
			// with an empty prev_hash: this private chain's signed genesis.
			genesis := c.next(t, live, &Block{Height: ^uint64(0), Timestamp: time.Unix(1700000000, 0)}, "bob", 1, "", producer)
			if genesis.Height != 0 || genesis.PrevHash != "" {
				t.Fatalf("fixture genesis at %d prev %q", genesis.Height, genesis.PrevHash)
			}
			if err := bp.TryAppendExternalBlock(genesis); err != nil {
				t.Fatalf("the pinned producer's signed block: %v", err)
			}
			aliceBefore := gateBalance(live, gateAlice)
			outsider, _ := newBFTKey(t)
			for _, tc := range []struct {
				name string
				blk  *Block
				want error
			}{
				{"unsigned, names the pinned producer", c.next(t, live, genesis, gateOutsider, 250, c.addrs[0], nil), ErrBlockUnsigned},
				{"unsigned, names nobody", c.next(t, live, genesis, gateOutsider, 250, "", nil), ErrExternalProducerNotAuthorized},
				{"signed by a key nobody pinned", c.next(t, live, genesis, gateOutsider, 250, "", outsider), ErrExternalProducerNotAuthorized},
			} {
				if err := bp.TryAppendExternalBlock(tc.blk); !errors.Is(err, tc.want) {
					t.Fatalf("%s: got %v, want %v", tc.name, err, tc.want)
				}
				if bp.ChainHeight() != 0 || gateBalance(live, gateAlice) != aliceBefore || gateBalance(live, gateOutsider) != 0 {
					t.Fatalf("%s: state moved", tc.name)
				}
			}
			if err := bp.TryAppendExternalBlock(c.next(t, live, genesis, "bob", 1, "", producer)); err != nil {
				t.Fatalf("the pinned producer's next block: %v", err)
			}
		})
	}
}
