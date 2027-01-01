package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"unicode/utf8"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

// The UTF-8-digest create: a create from a fixed-seed key, at nonce 0 with
// the 100-dust fee, whose 32-byte signing digest is valid UTF-8.
// qsdm20UTF8Supply is the smallest supply from 1 up that gives such a digest.
// It was found once, offline, by a scratch program outside the tree; the
// tests only check it and never search.
const (
	qsdm20UTF8Seed   = "qsdm20 digest admission test key"
	qsdm20UTF8Supply = "106359333"
	qsdm20UTF8Digest = "4d2bc693ce921d2acabb690f34c490723738073056137a09045d1b4235362e7b"
)

// qsdm20UTF8Wallet is the fixed-seed wallet that signs the UTF-8-digest
// create.
func qsdm20UTF8Wallet(t *testing.T) qsdm20APIWallet {
	t.Helper()
	seed := sha256.Sum256([]byte(qsdm20UTF8Seed))
	public, private := mldsa87.NewKeyFromSeed(&seed)
	pub, err := public.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	return qsdm20APIWallet{private: private, pub: pub, address: hex.EncodeToString(sum[:])}
}

func qsdm20UTF8Create() chain.QSDM20Action {
	return createAction("UTF", qsdm20UTF8Supply, qsdm20UTF8Supply, chain.QSDM20MintNone, "")
}

// qsdm20UTF8Request is the signed UTF-8-digest create, once its digest is
// checked to be the pinned one and valid UTF-8.
func qsdm20UTF8Request(t *testing.T, w qsdm20APIWallet) QSDM20SubmitRequest {
	t.Helper()
	digest := chain.QSDM20SigningDigest(w.address, 0, chain.QSDM20MinFeeDust, qsdm20UTF8Create())
	if hex.EncodeToString(digest) != qsdm20UTF8Digest || !utf8.Valid(digest) {
		t.Fatalf("setup: the create's digest is %x (valid UTF-8: %v), want %s", digest, utf8.Valid(digest), qsdm20UTF8Digest)
	}
	return w.request(t, 0, chain.QSDM20MinFeeDust, qsdm20UTF8Create())
}

// qsdm20SignAgain422 is the whole body the submit route answers for the
// UTF-8-digest create at the 100-dust fee.
const qsdm20SignAgain422 = `{"error":"Unprocessable Entity","message":"sign it again with --fee-dust 101 (a fee of 101 dust)","status":422}` + "\n"

func qsdm20JSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// A token transaction whose signing digest is valid UTF-8 is not admitted:
// the route answers 422 with a message that asks for it signed again one
// dust higher and names no reason. Every other check comes first, so a
// transaction that is wrong for another reason gets that reason. It takes
// no per-address slot and no queue slot. Signed again as asked, the same
// create is admitted, as is every transaction with an ordinary digest.
func TestQSDM20SubmitRefusesAUTF8Digest(t *testing.T) {
	withTrustedProxy(t, false)
	r := newQSDM20APIRig(t, 1)
	w := qsdm20UTF8Wallet(t)
	refusedReq := qsdm20UTF8Request(t, w)
	refusedTx, err := QSDM20TxFromRequest(refusedReq)
	if err != nil {
		t.Fatal(err)
	}
	again := w.request(t, 0, chain.QSDM20MinFeeDust+1, qsdm20UTF8Create())
	againTx, err := QSDM20TxFromRequest(again)
	if err != nil {
		t.Fatal(err)
	}
	if utf8.Valid(chain.QSDM20SigningDigest(w.address, 0, chain.QSDM20MinFeeDust+1, qsdm20UTF8Create())) {
		t.Fatal("setup: the digest at 101 dust is valid UTF-8 too")
	}
	const visitor = "127.18.52.86"
	port := 40000
	from := func(body []byte) *httptest.ResponseRecorder {
		port++ // a new connection, a new source port
		return qsdm20SubmitFrom(r.mux, fmt.Sprintf("%s:%d", visitor, port), body)
	}
	refused := func(what string, size int) {
		t.Helper()
		if rec := from(qsdm20JSON(t, refusedReq)); rec.Code != http.StatusUnprocessableEntity || rec.Body.String() != qsdm20SignAgain422 {
			t.Fatalf("%s: %d %q, want exactly %q", what, rec.Code, rec.Body.String(), qsdm20SignAgain422)
		}
		if _, ok := r.pool.Get(refusedTx.ID); ok || r.pool.Size() != size {
			t.Fatalf("%s: the refused tx reached the pool (size %d, want %d)", what, r.pool.Size(), size)
		}
	}
	accepted := func(what string, body []byte, id string) {
		t.Helper()
		var resp QSDM20SubmitResponse
		if rec := from(body); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil ||
			resp.MempoolStatus != "submitted" || resp.TxID != id {
			t.Fatalf("%s: %d %s, want 200 submitted", what, rec.Code, rec.Body.String())
		}
	}

	// The order: while the sender has no account, CheckQSDM20Tx refuses the
	// transaction, and the route answers with its reason, not with the
	// request to sign it again.
	notFound := `{"error":"Unprocessable Entity","message":"sender ` + w.address + ` not found","status":422}` + "\n"
	if rec := from(qsdm20JSON(t, refusedReq)); rec.Code != http.StatusUnprocessableEntity || rec.Body.String() != notFound {
		t.Fatalf("before the sender has an account: %d %q, want exactly %q", rec.Code, rec.Body.String(), notFound)
	}
	if r.pool.Size() != 0 {
		t.Fatalf("pool size %d after the refusal, want 0", r.pool.Size())
	}
	r.accounts.Credit(w.address, 1)

	// The per-address share: the refusal, twice, takes none of the visitor's
	// QSDM20MaxPendingTxsPerAddress slots.
	refused("the UTF-8 digest", 0)
	refused("the UTF-8 digest again", 0)
	accepted("signed again at 101 dust", qsdm20JSON(t, again), againTx.ID)
	n := QSDM20MaxPendingTxsPerAddress
	bodies, ids := qsdm20Creates(t, r, n, "PLAIN")
	for i := 0; i < n-1; i++ {
		var req QSDM20SubmitRequest
		if err := json.Unmarshal(bodies[i], &req); err != nil {
			t.Fatal(err)
		}
		if utf8.Valid(chain.QSDM20SigningDigest(req.Sender, req.Nonce, req.FeeDust, req.Payload)) {
			t.Fatalf("setup: create %d has a valid UTF-8 digest", i)
		}
		accepted(fmt.Sprintf("ordinary create %d", i+1), bodies[i], ids[i])
	}
	if rec := from(bodies[n-1]); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != qsdm20QueueFull503 {
		t.Fatalf("send %d from the visitor: %d %q, want the busy 503", n+1, rec.Code, rec.Body.String())
	}
	if r.pool.Size() != n {
		t.Fatalf("pool size %d, want %d", r.pool.Size(), n)
	}

	// The queue: with one slot left the refusal does not take it, and the
	// transaction signed again does.
	p := mempool.New(mempool.DefaultConfig())
	SetQSDM20Mempool(p)
	for i := 0; i < QSDM20MaxPendingTxs-1; i++ {
		if err := p.Add(&mempool.Tx{ID: fmt.Sprintf("filler-%03d", i), Sender: fmt.Sprintf("%064x", i),
			Fee: chain.DustToCell(chain.QSDM20MinFeeDust), ContractID: chain.QSDM20ContractID}); err != nil {
			t.Fatal(err)
		}
	}
	r.pool = p
	refused("the UTF-8 digest, one queue slot left", QSDM20MaxPendingTxs-1)
	accepted("signed again, into the last queue slot", qsdm20JSON(t, again), againTx.ID)
	if rec := from(bodies[n-1]); rec.Code != http.StatusServiceUnavailable || rec.Body.String() != qsdm20QueueFull503 {
		t.Fatalf("on a full queue: %d %q, want the busy 503", rec.Code, rec.Body.String())
	}
}

// The rule is admission only. A block that carries the UTF-8-digest create is
// valid: the producer applies it, an unchanged follower appends the block
// decoded from its JSON, with the same hash and roots, and has the token, and
// a boot replay of the create at the block's height gives the same token
// root. Block 0 is the funder's heartbeat, so the create is in block 1, the
// first height at which token transactions apply and replay.
func TestQSDM20UTF8DigestBlockAppliesOnFollower(t *testing.T) {
	prev := chain.QSDM20ActivationHeight()
	chain.SetQSDM20ActivationHeight(1)
	t.Cleanup(func() { chain.SetQSDM20ActivationHeight(prev) })
	w := qsdm20UTF8Wallet(t)
	tx, err := QSDM20TxFromRequest(qsdm20UTF8Request(t, w))
	if err != nil {
		t.Fatal(err)
	}
	node := func() (*chain.BlockProducer, *mempool.Mempool, *chain.EnrollmentAwareApplier) {
		accounts := chain.NewAccountStore()
		accounts.Credit(w.address, 1)
		accounts.Credit(chain.MiningRewardFunderAddress, 1)
		aware := chain.NewEnrollmentAwareApplier(accounts, nil)
		aware.SetQSDM20StateStore(chain.NewQSDM20StateStore())
		pool := mempool.New(mempool.DefaultConfig())
		bp := chain.NewBlockProducer(pool, aware, chain.DefaultProducerConfig())
		aware.SetHeightFn(func() uint64 { return bp.TipHeight() + 1 })
		return bp, pool, aware
	}
	producer, pool, producerAware := node()
	follower, _, followerAware := node()
	// follow appends blk on the follower, decoded from its JSON: the hash,
	// the block root and both nodes' applier roots must be equal.
	follow := func(blk *chain.Block) {
		t.Helper()
		var wire chain.Block
		if err := json.Unmarshal(qsdm20JSON(t, blk), &wire); err != nil {
			t.Fatal(err)
		}
		if err := follower.TryAppendExternalBlock(&wire); err != nil {
			t.Fatalf("the follower refused block %d: %v", blk.Height, err)
		}
		got, ok := follower.LatestBlock()
		if !ok || got.Height != blk.Height || got.Hash != blk.Hash || got.StateRoot != blk.StateRoot ||
			followerAware.StateRoot() != producerAware.StateRoot() {
			t.Fatalf("follower tip %+v, producer block %d %s %s", got, blk.Height, blk.Hash, blk.StateRoot)
		}
	}

	// Block 0: the funder's heartbeat, sealed as the block driver seals it.
	heartbeat := &mempool.Tx{ID: "solo-heartbeat-0-1790000000000000000", Sender: chain.MiningRewardFunderAddress,
		Recipient: chain.MiningRewardFunderAddress}
	genesis, err := producer.ProduceBlockLead([]*mempool.Tx{heartbeat})
	if err != nil || genesis.Height != 0 || len(genesis.Transactions) != 1 {
		t.Fatalf("block 0: %+v, %v", genesis, err)
	}
	follow(genesis)

	// Block 1: the UTF-8-digest create.
	if err := producerAware.CheckQSDM20Tx(tx); err != nil {
		t.Fatalf("the UTF-8-digest create does not pass CheckQSDM20Tx: %v", err)
	}
	if err := pool.Add(tx); err != nil {
		t.Fatal(err)
	}
	blk, err := producer.ProduceBlock()
	if err != nil {
		t.Fatalf("ProduceBlock: %v", err)
	}
	if blk.Height != 1 || len(blk.Transactions) != 1 || blk.Transactions[0].ID != tx.ID {
		t.Fatalf("block %d carries %d txs, want block 1 with the UTF-8-digest create", blk.Height, len(blk.Transactions))
	}
	follow(blk)
	id := chain.QSDM20TokenID(w.address, 0)
	for name, aware := range map[string]*chain.EnrollmentAwareApplier{"producer": producerAware, "follower": followerAware} {
		if tok, ok := aware.QSDM20StateStore().Token(id); !ok || tok.Supply != qsdm20UTF8Supply || tok.Issuer != w.address ||
			tok.CreatedHeight != blk.Height {
			t.Fatalf("%s: token %+v (found %v)", name, tok, ok)
		}
	}
	if a, b := producerAware.QSDM20StateStore().StateRoot(), followerAware.QSDM20StateStore().StateRoot(); a != b {
		t.Fatalf("token roots %s (producer) and %s (follower)", a, b)
	}

	// A boot replays the block's token transaction at the block's height.
	replayed := chain.NewQSDM20StateStore()
	if err := replayed.ApplyHistoricalTx(blk.Transactions[0], blk.Height); err != nil {
		t.Fatalf("replay of the create at height %d: %v", blk.Height, err)
	}
	if got, want := replayed.StateRoot(), producerAware.QSDM20StateStore().StateRoot(); got != want {
		t.Fatalf("replayed token root %s, live %s", got, want)
	}
}
