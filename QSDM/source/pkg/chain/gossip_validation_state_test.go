package chain

// HandleIncoming marks every refusal that depends only on this node's state with ErrGossipLocalState,
// keeps the message and the underlying error, still returns GossipRejected and admits nothing. Content faults are
// never marked.

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

func TestGossipValidator_StateRefusalsAreMarked(t *testing.T) {
	const fee = 0.000001
	cases := []struct {
		name    string
		want    string // the message, unchanged
		wantErr error  // still in the chain, when set
		run     func(t *testing.T, s *testMLDSASigner) (*mempool.Mempool, *SignedTx, *GossipValidator)
	}{
		{"duplicate of a held transaction", "nonce too low", nil, func(t *testing.T, s *testMLDSASigner) (*mempool.Mempool, *SignedTx, *GossipValidator) {
			as := NewAccountStore()
			as.Credit(s.Address(), 1)
			gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(as), DefaultGossipValidationConfig())
			pool := mempool.New(mempool.DefaultConfig())
			stx := s.Sign(t, &mempool.Tx{ID: "dup", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 0})
			if v, err := gv.HandleIncoming(pool, stx); v != GossipAccepted {
				t.Fatalf("precondition: %s %v", v, err)
			}
			return pool, stx, gv
		}},
		{"nonce beyond the future window", "nonce too far in future", nil, func(t *testing.T, s *testMLDSASigner) (*mempool.Mempool, *SignedTx, *GossipValidator) {
			as := NewAccountStore()
			as.Credit(s.Address(), 1)
			gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(as), DefaultGossipValidationConfig())
			return mempool.New(mempool.DefaultConfig()), s.Sign(t, &mempool.Tx{ID: "far", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 9}), gv
		}},
		{"unknown sender", "not found", nil, func(t *testing.T, s *testMLDSASigner) (*mempool.Mempool, *SignedTx, *GossipValidator) {
			gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(NewAccountStore()), DefaultGossipValidationConfig())
			return mempool.New(mempool.DefaultConfig()), s.Sign(t, &mempool.Tx{ID: "unknown", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 0}), gv
		}},
		{"insufficient balance", "insufficient available balance", nil, func(t *testing.T, s *testMLDSASigner) (*mempool.Mempool, *SignedTx, *GossipValidator) {
			as := NewAccountStore()
			as.Credit(s.Address(), 0.05)
			gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(as), DefaultGossipValidationConfig())
			return mempool.New(mempool.DefaultConfig()), s.Sign(t, &mempool.Tx{ID: "poor", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 0}), gv
		}},
		{"pool full", "mempool is full", mempool.ErrMempoolFull, func(t *testing.T, s *testMLDSASigner) (*mempool.Mempool, *SignedTx, *GossipValidator) {
			other := newTestMLDSASigner(t)
			as := NewAccountStore()
			as.Credit(s.Address(), 1)
			as.Credit(other.Address(), 1)
			gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(as), DefaultGossipValidationConfig())
			pool := mempool.New(mempool.Config{MaxSize: 1, MaxTxAge: time.Hour, EvictInterval: time.Hour})
			if v, err := gv.HandleIncoming(pool, other.Sign(t, &mempool.Tx{ID: "rich", Sender: other.Address(), Recipient: "bob", Amount: 0.1, Fee: 0.5, Nonce: 0})); v != GossipAccepted {
				t.Fatalf("precondition: %s %v", v, err)
			}
			return pool, s.Sign(t, &mempool.Tx{ID: "cheap", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 0}), gv
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestMLDSASigner(t)
			pool, stx, gv := tc.run(t, s)
			before := pool.Size()
			verdict, err := gv.HandleIncoming(pool, stx)
			if verdict != GossipRejected || err == nil {
				t.Fatalf("verdict %s err %v, want a rejection", verdict, err)
			}
			if !errors.Is(err, ErrGossipLocalState) {
				t.Fatalf("a refusal by this node's state is not marked: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), ErrGossipLocalState.Error()) {
				t.Fatalf("message changed: %q", err.Error())
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("the underlying error is lost: %v", err)
			}
			if pool.Size() != before {
				t.Fatal("a refused transaction changed the pool")
			}
		})
	}
}

func TestGossipValidator_ContentFaultsAreNotMarked(t *testing.T) {
	const fee = 0.000001
	s := newTestMLDSASigner(t)
	as := NewAccountStore()
	as.Credit(s.Address(), 1)
	gv := NewGossipValidator(NewSigVerifier(), NewTxValidator(as), DefaultGossipValidationConfig())
	pool := mempool.New(mempool.DefaultConfig())

	badSig := s.Sign(t, &mempool.Tx{ID: "bad-sig", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 0})
	badSig.Signature[0] ^= 0xff
	for name, stx := range map[string]*SignedTx{
		"bad signature":   badSig,
		"fee below floor": s.Sign(t, &mempool.Tx{ID: "low-fee", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee / 2, Nonce: 0}),
		"family":          s.Sign(t, &mempool.Tx{ID: "family", Sender: s.Address(), Recipient: "bob", Amount: 0.1, Fee: fee, Nonce: 0, ContractID: "qsdm/enroll/v1"}),
		"negative amount": s.Sign(t, &mempool.Tx{ID: "negative", Sender: s.Address(), Recipient: "bob", Amount: -1, Fee: fee, Nonce: 0}),
		"empty recipient": s.Sign(t, &mempool.Tx{ID: "no-recipient", Sender: s.Address(), Amount: 0.1, Fee: fee, Nonce: 0}),
		// A malformed field is a content fault even when the nonce is also stale.
		"negative amount, stale nonce": func() *SignedTx {
			as.GetOrCreate(s.Address()).Nonce = 3
			return s.Sign(t, &mempool.Tx{ID: "negative-stale", Sender: s.Address(), Recipient: "bob", Amount: -1, Fee: fee, Nonce: 0})
		}(),
	} {
		verdict, err := gv.HandleIncoming(pool, stx)
		if verdict != GossipRejected || err == nil {
			t.Fatalf("%s: verdict %s err %v, want a rejection", name, verdict, err)
		}
		if errors.Is(err, ErrGossipLocalState) {
			t.Fatalf("%s: a content fault is marked as this node's state: %v", name, err)
		}
	}
	if pool.Size() != 0 {
		t.Fatal("a faulty transaction entered the pool")
	}
}
