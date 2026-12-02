package chain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

// The Hashcash work nonce (22 bits) of the deferred-bond payload below; the
// digest binds the payload only (cmd/qsdm hl1rDeferredEnrollNonceA).
const eaDeferredWorkNonce = 1724045

type eaWallet struct {
	sk    *mldsa87.PrivateKey
	pub   []byte
	owner string
}

func newEAWallet(t *testing.T) *eaWallet {
	t.Helper()
	pk, sk, err := mldsa87.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := pk.MarshalBinary()
	sum := sha256.Sum256(pub)
	return &eaWallet{sk: sk, pub: pub, owner: hex.EncodeToString(sum[:])}
}

func (w *eaWallet) sign(t *testing.T, id string, nonce uint64, fee float64, payload []byte) *mempool.Tx {
	t.Helper()
	tx := &mempool.Tx{ID: id, Sender: w.owner, Nonce: nonce, Fee: fee, Payload: payload, ContractID: enrollment.SignedContractID}
	env, err := enrollment.EnvelopeFromTransaction(tx)
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := env.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(w.sk, canonical, nil, true, sig); err != nil {
		t.Fatal(err)
	}
	tx.PublicKey, tx.Signature = hex.EncodeToString(w.pub), hex.EncodeToString(sig)
	return tx
}

func eaBonded(t *testing.T, node, gpu string) []byte {
	t.Helper()
	raw, err := enrollment.EncodeEnrollPayload(enrollment.EnrollPayload{NodeID: node, GPUUUID: gpu,
		HMACKey: bytes.Repeat([]byte{0xCD}, 32), StakeDust: mining.MinEnrollStakeDust})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func eaDeferred(t *testing.T) []byte {
	t.Helper()
	raw, err := enrollment.EncodeEnrollPayload(enrollment.EnrollPayload{NodeID: "hl1r-deferred-node", GPUUUID: "GPU-hl1r-0000-deferred",
		HMACKey: bytes.Repeat([]byte{0xAB}, 32), BondMode: enrollment.BondModeMiningRewards, WorkNonce: eaDeferredWorkNonce})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func eaUnenroll(t *testing.T, node string) []byte {
	t.Helper()
	raw, err := enrollment.EncodeUnenrollPayload(enrollment.UnenrollPayload{NodeID: node, Reason: "retiring"})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

type eaFixture struct {
	bp       *BlockProducer
	pool     *mempool.Mempool
	accounts *AccountStore
	state    *enrollment.InMemoryState
	receipts *ReceiptStore
}

func newEAFixture(t *testing.T) *eaFixture {
	t.Helper()
	pool := mempool.New(mempool.DefaultConfig())
	pool.SetAdmissionChecker(enrollment.AdmissionChecker(nil))
	accounts := NewAccountStore()
	state := enrollment.NewInMemoryState()
	aware := NewEnrollmentAwareApplier(accounts, NewEnrollmentApplier(accounts, state))
	bp := NewBlockProducer(pool, aware, DefaultProducerConfig())
	aware.SetHeightFn(func() uint64 { return bp.TipHeight() + 1 })
	receipts := NewReceiptStore()
	bp.SetAppendReceiptStore(receipts)
	return &eaFixture{bp: bp, pool: pool, accounts: accounts, state: state, receipts: receipts}
}

// The submitter admits exactly the enroll/unenroll txs that would apply at
// the committed tip, and an admitted tx applies in ProduceBlock.
func TestEnrollmentSubmitterAdmission(t *testing.T) {
	f := newEAFixture(t)
	sub := f.bp.EnrollmentSubmitter()
	rich, poor, stranger := newEAWallet(t), newEAWallet(t), newEAWallet(t)
	f.accounts.Credit(rich.owner, 25)
	f.accounts.Credit(poor.owner, 5)

	refused := func(name string, tx *mempool.Tx, want string) {
		t.Helper()
		err := sub.Add(tx)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: Add = %v, want an error containing %q", name, err, want)
		}
		if tx != nil {
			if _, ok := f.pool.Get(tx.ID); ok {
				t.Fatalf("%s: refused tx is in the pool", name)
			}
		}
	}
	refused("nil", nil, "required")
	refused("v1 contract", &mempool.Tx{ID: "v1", Sender: rich.owner, ContractID: enrollment.ContractID}, "contract_id")
	refused("wallet transfer", &mempool.Tx{ID: "wt", Sender: rich.owner, ContractID: WalletTransferContractID}, "contract_id")
	resv := rich.sign(t, "solo-reward-1", 0, 0, eaBonded(t, "rich-node", "GPU-rich-0001"))
	if err := sub.Add(resv); !errors.Is(err, mempool.ErrDuplicateTx) {
		t.Fatalf("reserved prefix: %v", err)
	}
	refused("bad nonce", rich.sign(t, "e-nonce", 3, 0, eaBonded(t, "rich-node", "GPU-rich-0001")), "nonce mismatch")
	refused("insufficient", poor.sign(t, "e-poor", 0, 0, eaBonded(t, "poor-node", "GPU-poor-0001")), "balance")
	refused("no account (bonded)", stranger.sign(t, "e-stranger", 0, 0, eaBonded(t, "s-node", "GPU-s-0001")), "no account")
	refused("deferred with a fee and no account", stranger.sign(t, "e-def-fee", 0, 0.5, eaDeferred(t)), "not found")
	refused("unenroll unknown node", rich.sign(t, "u-unknown", 0, 0, eaUnenroll(t, "nobody")), "not enrolled")
	// A forged signature passes the dry run and is refused by the pool gate.
	forged := rich.sign(t, "e-forged", 0, 0, eaBonded(t, "rich-node", "GPU-rich-0001"))
	forged.Signature = strings.Repeat("00", mldsa87.SignatureSize)
	refused("forged signature", forged, "signature")

	// Admitted: a bonded enroll, and a zero-balance deferred-bond enroll from
	// a wallet with no account (nonce 0, no fee).
	bonded := rich.sign(t, "e-rich", 0, 0.01, eaBonded(t, "rich-node", "GPU-rich-0001"))
	if err := sub.Add(bonded); err != nil {
		t.Fatalf("bonded enroll: %v", err)
	}
	deferred := stranger.sign(t, "e-deferred", 0, 0, eaDeferred(t))
	if err := sub.Add(deferred); err != nil {
		t.Fatalf("deferred enroll: %v", err)
	}
	if err := sub.Add(bonded); !errors.Is(err, mempool.ErrDuplicateTx) {
		t.Fatalf("re-add: %v", err)
	}
	blk, err := f.bp.ProduceBlock()
	if err != nil || len(blk.Transactions) != 2 {
		t.Fatalf("ProduceBlock: %v (%d txs)", err, len(blk.Transactions))
	}
	for _, n := range []struct{ node, owner string }{{"rich-node", rich.owner}, {"hl1r-deferred-node", stranger.owner}} {
		rec, err := f.state.Lookup(n.node)
		if err != nil || rec == nil || rec.Owner != n.owner || !rec.Active() {
			t.Fatalf("record %s = %+v, %v", n.node, rec, err)
		}
	}
	f.receipts.Store(&TxReceipt{TxID: "e-rich", BlockHeight: blk.Height, Status: ReceiptSuccess})

	// After the block: a receipt ID is never reused, the node and GPU are
	// taken, and the owner can unenroll at its new nonce (a non-owner cannot).
	if err := sub.Add(rich.sign(t, "e-rich", 1, 0, eaBonded(t, "rich-node-2", "GPU-rich-0002"))); !errors.Is(err, mempool.ErrDuplicateTx) {
		t.Fatalf("receipt ID reuse: %v", err)
	}
	refused("node taken", poor.sign(t, "e-taken", 0, 0, eaDeferred(t)), "node_id")
	refused("not owner", poor.sign(t, "u-not-owner", 0, 0, eaUnenroll(t, "rich-node")), "owned by")
	refused("unenroll old nonce", rich.sign(t, "u-old", 0, 0, eaUnenroll(t, "rich-node")), "nonce mismatch")
	if err := sub.Add(rich.sign(t, "u-rich", 1, 0, eaUnenroll(t, "rich-node"))); err != nil {
		t.Fatalf("unenroll: %v", err)
	}
	if err := sub.Add(stranger.sign(t, "u-deferred", 1, 0, eaUnenroll(t, "hl1r-deferred-node"))); err != nil {
		t.Fatalf("zero-fee unenroll of the deferred node: %v", err)
	}
	blk, err = f.bp.ProduceBlock()
	if err != nil || len(blk.Transactions) != 2 {
		t.Fatalf("ProduceBlock 2: %v", err)
	}
	if rec, _ := f.state.Lookup("rich-node"); rec == nil || rec.Active() {
		t.Fatalf("rich-node still active: %+v", rec)
	}
	refused("already unenrolled", rich.sign(t, "u-again", 2, 0, eaUnenroll(t, "rich-node")), "unenrolled")
}

// Unwired producers fail closed.
func TestEnrollmentSubmitterUnwired(t *testing.T) {
	w := newEAWallet(t)
	tx := w.sign(t, "e", 0, 0, eaDeferred(t))
	var nilSub *enrollmentSubmitter
	if err := nilSub.Add(tx); !errors.Is(err, ErrEnrollmentAdmission) {
		t.Fatalf("nil submitter: %v", err)
	}
	// No receipt store.
	pool := mempool.New(mempool.DefaultConfig())
	accounts := NewAccountStore()
	aware := NewEnrollmentAwareApplier(accounts, NewEnrollmentApplier(accounts, enrollment.NewInMemoryState()))
	bp := NewBlockProducer(pool, aware, DefaultProducerConfig())
	if err := bp.EnrollmentSubmitter().Add(tx); !errors.Is(err, ErrEnrollmentAdmission) {
		t.Fatalf("no receipts: %v", err)
	}
	// A plain AccountStore applier has no enrollment.
	bp2 := NewBlockProducer(mempool.New(mempool.DefaultConfig()), NewAccountStore(), DefaultProducerConfig())
	bp2.SetAppendReceiptStore(NewReceiptStore())
	if err := bp2.EnrollmentSubmitter().Add(tx); !errors.Is(err, ErrEnrollmentAdmission) || !strings.Contains(err.Error(), "not wired") {
		t.Fatalf("account-store applier: %v", err)
	}
	if pool.Size() != 0 {
		t.Fatal("pool not empty")
	}
}
