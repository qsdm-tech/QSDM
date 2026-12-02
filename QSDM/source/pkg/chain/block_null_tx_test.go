package chain

import (
	"encoding/json"
	"testing"
)

// rc1103: a block decoded from JSON can carry null transactions. computeTxRoot
// dereferenced them at heights below the tx content-root activation (or at
// every height while it is off), and it runs on peer input before any
// signature check: block gossip (BlockPropagator.handleBlock -> validateBlock
// -> recomputeHash), BFT proposals (validateInboundProposeBlock) and
// VerifyBlockSignature. One such message took the node down. Each test below
// panicked before the fix.

// withLegacyTxRoot is in merkle_inclusion_depth_test.go.

func nullTxBlock(t *testing.T) *Block {
	t.Helper()
	var b Block
	raw := `{"height":3,"prev_hash":"p","hash":"h","state_root":"r","transactions":[{"ID":"tx-1"},null,null]}`
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(b.Transactions) != 3 || b.Transactions[1] != nil || b.Transactions[2] != nil {
		t.Fatalf("the test block must carry null entries: %+v", b.Transactions)
	}
	return &b
}

func TestComputeBlockHashWithNullTransactions(t *testing.T) {
	withLegacyTxRoot(t)
	b := nullTxBlock(t)
	h1 := computeBlockHash(b)
	if h1 == "" || h1 != computeBlockHash(b) {
		t.Fatalf("hash %q is not stable", h1)
	}
	// A null entry is an empty-ID leaf: the same root as explicit empty IDs.
	if got, want := computeTxRoot(b.Transactions, b.Height), BuildMerkleTree([]string{"tx-1", "", ""}).Root; got != want {
		t.Fatalf("tx root %s, want %s", got, want)
	}
	// At content-root heights TxContentDigest already hashed nil; unchanged.
	SetTxContentRootActivationHeight(1)
	if got := computeTxRoot(b.Transactions, b.Height); got == "" {
		t.Fatal("content root of a block with null entries is empty")
	}
}

func TestBlockGossipWithNullTransactionsIsRejected(t *testing.T) {
	withLegacyTxRoot(t)
	bp := &BlockPropagator{}
	b := nullTxBlock(t)
	if bp.validateBlock(b) {
		t.Fatal("an unsigned gossiped block with null entries validated")
	}
	bp.handleBlock(b, "peer")
	resp, err := json.Marshal(BlockResponse{Blocks: []*Block{b}})
	if err != nil {
		t.Fatal(err)
	}
	bp.handleMessageFrom(BlockP2PMessage{Kind: BlockMessageResponse, Payload: resp}, "peer")
	if bp.SeenCount() != 0 {
		t.Fatalf("a rejected block was recorded as seen (%d)", bp.SeenCount())
	}
}

func TestVerifyBlockSignatureWithNullTransactions(t *testing.T) {
	withLegacyTxRoot(t)
	// Below the signed-consensus height an unsigned block may verify; what
	// matters here is that hashing it no longer panics. Gossip still rejects
	// it on the hash check (TestBlockGossipWithNullTransactionsIsRejected).
	b := nullTxBlock(t)
	_ = VerifyBlockSignature(b)
	b.Hash = computeBlockHash(b)
	_ = VerifyBlockSignature(b)
}

func TestBFTProposeWithNullTransactionsIsRejected(t *testing.T) {
	withLegacyTxRoot(t)
	b := nullTxBlock(t)
	m := &BFTWireProposeMsg{Height: b.Height, BlockHash: b.StateRoot, Block: b}
	if err := validateInboundProposeBlock(m); err == nil {
		t.Fatal("a proposal whose block hash does not match was accepted")
	}
	// The raw wire form an attacker would send, decoded the way ingress does.
	raw := []byte(`{"kind":"bft_propose","payload":{"height":3,"block_hash":"r","block":{"height":3,"state_root":"r","transactions":[null]}}}`)
	kind, payload, err := UnmarshalBFTWire(raw)
	if err != nil || kind != BFTWirePropose {
		t.Fatalf("wire decode: kind %q err %v", kind, err)
	}
	var wm BFTWireProposeMsg
	if err := json.Unmarshal(payload, &wm); err != nil {
		t.Fatal(err)
	}
	if err := validateInboundProposeBlock(&wm); err == nil {
		t.Fatal("the wire proposal with a null transaction was accepted")
	}
}
