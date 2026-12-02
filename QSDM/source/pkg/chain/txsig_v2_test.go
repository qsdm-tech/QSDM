package chain

// The v2 SignedTx digest (txsig.go). The retired v1 digest is kept here, as
// the earlier releases computed it, only to sign what a v1 client would send.

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
)

// txSigningHashV1 is the retired v1 digest, unchanged.
func txSigningHashV1(tx *mempool.Tx) []byte {
	h := sha256.New()
	fmt.Fprintf(h, "%s:%s:%s:%.8f:%.8f:%d:%d",
		tx.ID, tx.Sender, tx.Recipient,
		tx.Amount, tx.Fee, tx.GasLimit, tx.Nonce)
	if tx.ContractID != "" {
		fmt.Fprintf(h, ":cid:%s", tx.ContractID)
	}
	if len(tx.Payload) > 0 {
		h.Write(tx.Payload)
	}
	return h.Sum(nil)
}

// signV1 signs tx's v1 digest with s's key, as a v1 client would.
func (s *testMLDSASigner) signV1(t *testing.T, tx *mempool.Tx) *SignedTx {
	t.Helper()
	sig := make([]byte, mldsa87.SignatureSize)
	if err := mldsa87.SignTo(s.sk, txSigningHashV1(tx), nil, true, sig); err != nil {
		t.Fatal(err)
	}
	return &SignedTx{Tx: tx, Signature: sig, PublicKey: append([]byte(nil), s.pub...), Algorithm: SigMLDSA}
}

// boundaryPairs are pairs of different transactions that differ only in where
// one field ends and the next begins, or by less than 1e-8. from is the
// sender.
func boundaryPairs(from string) map[string][2]*mempool.Tx {
	body := []byte(`{"id":"t-1","sender":"` + from + `","recipient":"` + strings.Repeat("c", 64) + `","amount":900,"nonce":1}`)
	return map[string][2]*mempool.Tx{
		"a payload that begins with a contract tag, and that contract's call": {
			{ID: "t-1", Sender: from, Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 1,
				Payload: append([]byte(":cid:"+WalletTransferContractID), body...)},
			{ID: "t-1", Sender: from, Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 1,
				ContractID: WalletTransferContractID, Payload: body},
		},
		"the contract-ID/payload boundary": {
			{ID: "t-2", Sender: from, Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 2, ContractID: TaskContractID, Payload: []byte("x{}")},
			{ID: "t-2", Sender: from, Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 2, ContractID: TaskContractID + "x", Payload: []byte("{}")},
		},
		"a recipient holding ':' and the fields after it": {
			{ID: "t-3", Sender: from, Recipient: "bob", Amount: 5, Fee: 0.1, Nonce: 0,
				Payload: []byte(":7.00000000:0.20000000:0:1")},
			{ID: "t-3", Sender: from, Recipient: "bob:5.00000000:0.10000000:0:0", Amount: 7, Fee: 0.2, Nonce: 1},
		},
		"amounts closer than 1e-8": {
			{ID: "t-5", Sender: from, Recipient: "bob", Amount: 1.000000001, Fee: 0.000000001, Nonce: 3},
			{ID: "t-5", Sender: from, Recipient: "bob", Amount: 1.000000002, Fee: 0.000000004, Nonce: 3},
		},
	}
}

// Each pair gives two different v2 digests: every field is length-prefixed,
// the contract ID is always a field, and amounts are exact.
func TestTxSigV2_FieldBoundariesAreBound(t *testing.T) {
	signer := newTestMLDSASigner(t)
	for name, pair := range boundaryPairs(signer.Address()) {
		if string(TxSigningHashV2(pair[0])) == string(TxSigningHashV2(pair[1])) {
			t.Fatalf("%s: v2 gives both transactions one digest", name)
		}
	}
	// A field boundary between the id and the sender, at the digest level.
	x := &mempool.Tx{ID: "a:b", Sender: "c", Recipient: "r", Amount: 1}
	y := &mempool.Tx{ID: "a", Sender: "b:c", Recipient: "r", Amount: 1}
	if string(TxSigningHashV2(x)) == string(TxSigningHashV2(y)) {
		t.Fatal("id/sender boundary: v2 must tell the two apart")
	}
}

// A v2 signature over one transaction of each pair verifies for that
// transaction only; a v1 SignedTx is refused whichever of the two it carries.
func TestTxSigV2_SignatureCoversOneTransaction(t *testing.T) {
	signer := newTestMLDSASigner(t)
	sv := NewSigVerifier()
	for name, pair := range boundaryPairs(signer.Address()) {
		signed, other := pair[0], pair[1]

		old := signer.signV1(t, signed)
		for _, tx := range []*mempool.Tx{signed, other} {
			stx := &SignedTx{Tx: tx, Signature: old.Signature, PublicKey: old.PublicKey, Algorithm: SigMLDSA}
			if err := sv.Verify(stx); !errors.Is(err, ErrTxSigV1Retired) {
				t.Fatalf("%s: a v1 SignedTx must be refused as retired, got %v", name, err)
			}
		}

		stx := signer.Sign(t, signed)
		if err := sv.Verify(stx); err != nil {
			t.Fatalf("%s: the signed transaction: %v", name, err)
		}
		moved := &SignedTx{Tx: other, Signature: stx.Signature, PublicKey: stx.PublicKey, Algorithm: SigMLDSA,
			SigVersion: TxSigVersionV2}
		if err := sv.Verify(moved); err == nil || errors.Is(err, ErrTxSigV1Retired) {
			t.Fatalf("%s: the signature must not verify for the other transaction, got %v", name, err)
		}
	}
}

// v1 (version 0, i.e. absent, or 1) is refused and counted; an unknown version
// is refused but is not v1; the label decides, so a v2 signature labelled v1
// is refused too, and a v1 signature labelled v2 fails its check.
func TestTxSigV2_V1AndUnknownVersionsRefused(t *testing.T) {
	signer := newTestMLDSASigner(t)
	sv := NewSigVerifier()
	tx := &mempool.Tx{ID: "ver-1", Sender: signer.Address(), Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 0}

	for _, version := range []uint8{0, 1} {
		stx := signer.signV1(t, tx)
		stx.SigVersion = version
		before := TxSigV1Rejected()
		if err := sv.Verify(stx); !errors.Is(err, ErrTxSigV1Retired) {
			t.Fatalf("version %d: want ErrTxSigV1Retired, got %v", version, err)
		}
		if got := TxSigV1Rejected(); got != before+1 {
			t.Fatalf("version %d: the v1 refusal counter went %d -> %d", version, before, got)
		}
	}

	v2 := signer.Sign(t, tx)
	before := TxSigV1Rejected()
	for _, version := range []uint8{3, 255} {
		stx := *v2
		stx.SigVersion = version
		if err := sv.Verify(&stx); err == nil || errors.Is(err, ErrTxSigV1Retired) {
			t.Fatalf("version %d: want an unknown-version refusal, got %v", version, err)
		}
	}
	if TxSigV1Rejected() != before {
		t.Fatal("an unknown version was counted as v1")
	}

	relabelled := *v2
	relabelled.SigVersion = 0
	if err := sv.Verify(&relabelled); !errors.Is(err, ErrTxSigV1Retired) {
		t.Fatalf("a v2 signature labelled v1: %v", err)
	}
	v1as2 := signer.signV1(t, tx)
	v1as2.SigVersion = TxSigVersionV2
	if err := sv.Verify(v1as2); err == nil {
		t.Fatal("a v1 signature labelled v2 verified")
	}
	if err := sv.Verify(v2); err != nil {
		t.Fatalf("the v2 SignedTx: %v", err)
	}
}

// Honest transactions of each family gossip admits still verify, through a
// JSON round trip as the ingress receives them, with exact amounts.
func TestTxSigV2_HonestTransactionsVerify(t *testing.T) {
	signer := newTestMLDSASigner(t)
	sv := NewSigVerifier()
	for _, tx := range []*mempool.Tx{
		{ID: "h-plain", Sender: signer.Address(), Recipient: "bob", Amount: 1.23456789, Fee: 0.001, Nonce: 0},
		{ID: "h-wallet", Sender: signer.Address(), Recipient: strings.Repeat("c", 64), Amount: 2.000000001, Fee: 0.000000003,
			Nonce: 7, GasLimit: 21000, ContractID: WalletTransferContractID, Payload: []byte(`{"id":"h-wallet"}`)},
		{ID: "h-task", Sender: signer.Address(), Recipient: "", Amount: 0, Fee: 0, Nonce: 1 << 40,
			ContractID: TaskContractID, Payload: []byte(`{"id":"h-task","action":"stake","amount":1}`)},
	} {
		raw, err := json.Marshal(signer.Sign(t, tx))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"sig_version":2`) {
			t.Fatalf("%s: the wire form lacks sig_version 2: %s", tx.ID, raw)
		}
		var got SignedTx
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if err := sv.Verify(&got); err != nil {
			t.Fatalf("%s: %v", tx.ID, err)
		}
		got.Tx.Amount = math.Nextafter(got.Tx.Amount, math.Inf(1)) // one ulp, far below 1e-8
		if err := sv.Verify(&got); err == nil {
			t.Fatalf("%s: an amount one ulp larger still verified", tx.ID)
		}
	}
}

// Every field the digest covers changes it; the contract ID is a field even
// when empty, and a nil and an empty payload are the same (no payload).
func TestTxSigV2_EveryFieldIsBound(t *testing.T) {
	base := func() *mempool.Tx {
		return &mempool.Tx{ID: "f", Sender: "s", Recipient: "r", Amount: 1, Fee: 0.5, GasLimit: 3, Nonce: 4,
			ContractID: "c", Payload: []byte("p")}
	}
	ref := string(TxSigningHashV2(base()))
	for name, edit := range map[string]func(*mempool.Tx){
		"id":         func(tx *mempool.Tx) { tx.ID = "g" },
		"sender":     func(tx *mempool.Tx) { tx.Sender = "t" },
		"recipient":  func(tx *mempool.Tx) { tx.Recipient = "q" },
		"amount":     func(tx *mempool.Tx) { tx.Amount = math.Nextafter(1, 2) },
		"fee":        func(tx *mempool.Tx) { tx.Fee = math.Nextafter(0.5, 1) },
		"gas limit":  func(tx *mempool.Tx) { tx.GasLimit = -3 },
		"nonce":      func(tx *mempool.Tx) { tx.Nonce = 5 },
		"contract":   func(tx *mempool.Tx) { tx.ContractID = "" },
		"payload":    func(tx *mempool.Tx) { tx.Payload = []byte("q") },
		"no payload": func(tx *mempool.Tx) { tx.Payload = nil },
	} {
		tx := base()
		edit(tx)
		if string(TxSigningHashV2(tx)) == ref {
			t.Fatalf("changing the %s did not change the digest", name)
		}
	}
	a, b := base(), base()
	a.Payload, b.Payload = nil, []byte{}
	if string(TxSigningHashV2(a)) != string(TxSigningHashV2(b)) {
		t.Fatal("a nil and an empty payload must be the same field")
	}
}

// The encoding, written out independently: domain, id, sender, recipient,
// contract ID and payload as uvarint length + bytes; amount and fee as their
// float64 bits, gas limit and nonce, each 8 bytes big-endian. A plain transfer
// still carries its (empty) contract ID and payload fields. A client signs
// exactly this; the golden digests pin it.
func TestTxSigV2_DigestEncoding(t *testing.T) {
	for _, c := range []struct {
		tx     *mempool.Tx
		golden string
	}{
		{&mempool.Tx{ID: "enc-1", Sender: strings.Repeat("a", 64), Recipient: strings.Repeat("b", 64),
			Amount: 4.56, Fee: 0.00000001, GasLimit: 21000, Nonce: 9, ContractID: WalletTransferContractID,
			Payload: []byte(`{"k":"v"}`)}, "1e100a43e5f0065ccf99fb8546c2b893cc38aeca5284ded4968ce2d343570079"},
		{&mempool.Tx{ID: "enc-2", Sender: strings.Repeat("a", 64), Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 0},
			"e06fd4cb512dccaf6d0e222c4143b36a3951213eca7b54c7caeeefed49000ef6"},
	} {
		tx := c.tx
		var pre []byte
		str := func(s string) { pre = binary.AppendUvarint(pre, uint64(len(s))); pre = append(pre, s...) }
		u64 := func(v uint64) { pre = binary.BigEndian.AppendUint64(pre, v) }
		str("qsdm/signed-tx/v2")
		str(tx.ID)
		str(tx.Sender)
		str(tx.Recipient)
		u64(math.Float64bits(tx.Amount))
		u64(math.Float64bits(tx.Fee))
		u64(uint64(tx.GasLimit))
		u64(tx.Nonce)
		str(tx.ContractID)
		str(string(tx.Payload))
		want := sha256.Sum256(pre)
		got := TxSigningHashV2(tx)
		if string(got) != string(want[:]) {
			t.Fatalf("%s: digest %x, the written-out encoding gives %x", tx.ID, got, want)
		}
		if hex.EncodeToString(got) != c.golden {
			t.Fatalf("%s: golden digest changed: %x", tx.ID, got)
		}
	}
}

// At the gossip validator a v1 SignedTx is a content fault (not this node's
// state), so the ingress charges the sender; the v2 one is admitted.
func TestTxSigV2_GossipRefusesV1AsContentFault(t *testing.T) {
	signer := newTestMLDSASigner(t)
	as := NewAccountStore()
	as.Credit(signer.Address(), 10)
	pool := mempool.New(mempool.DefaultConfig())
	gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(as), DefaultGossipValidationConfig())
	tx := &mempool.Tx{ID: "gv-1", Sender: signer.Address(), Recipient: "bob", Amount: 1, Fee: 0.1, Nonce: 0}

	verdict, err := gv.HandleIncoming(pool, signer.signV1(t, tx))
	if verdict != GossipRejected || !errors.Is(err, ErrTxSigV1Retired) || errors.Is(err, ErrGossipLocalState) {
		t.Fatalf("v1: verdict %s err %v (want rejected, ErrTxSigV1Retired, not local state)", verdict, err)
	}
	if pool.Size() != 0 {
		t.Fatal("a v1 SignedTx entered the pool")
	}
	if verdict, err := gv.HandleIncoming(pool, signer.Sign(t, tx)); verdict != GossipAccepted || err != nil {
		t.Fatalf("v2: verdict %s err %v", verdict, err)
	}
}
