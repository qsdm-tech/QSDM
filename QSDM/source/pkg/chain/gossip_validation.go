package chain

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// GossipValidationConfig controls inbound transaction gossip validation.
type GossipValidationConfig struct {
	MinFee          float64
	MaxFutureNonce  uint64
	QuarantineTTL   time.Duration
	MaxQuarantine   int
}

// TransferMinFeeCell is the fee floor of a relayed CELL transfer (the gossip
// MinFee default below, 100 dust). QSDM-20 token transactions pay the same
// floor from their activation height (QSDM20MinFeeDust).
const TransferMinFeeCell = 0.000001

// DefaultGossipValidationConfig returns conservative defaults.
func DefaultGossipValidationConfig() GossipValidationConfig {
	return GossipValidationConfig{
		MinFee:         TransferMinFeeCell,
		MaxFutureNonce: 8,
		QuarantineTTL:  10 * time.Minute,
		MaxQuarantine:  5000,
	}
}

// QuarantineEntry stores transactions delayed from admission.
type QuarantineEntry struct {
	TxID       string    `json:"tx_id"`
	Sender     string    `json:"sender"`
	Reason     string    `json:"reason"`
	ReceivedAt time.Time `json:"received_at"`
	RetryAfter time.Time `json:"retry_after"`
}

// GossipVerdict indicates what happened to an incoming tx.
type GossipVerdict string

const (
	GossipAccepted    GossipVerdict = "accepted"
	GossipQuarantined GossipVerdict = "quarantined"
	GossipRejected    GossipVerdict = "rejected"
)

// GossipValidator validates and triages inbound gossiped transactions.
type GossipValidator struct {
	mu         sync.RWMutex
	cfg        GossipValidationConfig
	sig        *SigVerifier
	txv        *TxValidator
	quarantine map[string]QuarantineEntry // txID -> entry
}

// NewGossipValidator creates a gossip validator.
func NewGossipValidator(sig *SigVerifier, txv *TxValidator, cfg GossipValidationConfig) *GossipValidator {
	if cfg.QuarantineTTL <= 0 {
		cfg.QuarantineTTL = 10 * time.Minute
	}
	if cfg.MaxFutureNonce == 0 {
		cfg.MaxFutureNonce = 8
	}
	if cfg.MaxQuarantine <= 0 {
		cfg.MaxQuarantine = 5000
	}
	return &GossipValidator{
		cfg:        cfg,
		sig:        sig,
		txv:        txv,
		quarantine: make(map[string]QuarantineEntry),
	}
}

// HandleIncoming validates a signed tx and either admits it, quarantines it, or rejects it.
func (gv *GossipValidator) HandleIncoming(pool *mempool.Mempool, stx *SignedTx) (GossipVerdict, error) {
	if stx == nil || stx.Tx == nil {
		return GossipRejected, fmt.Errorf("nil signed transaction")
	}
	tx := stx.Tx

	// 2026-11-06: gossip admitted a SignedTx of ANY
	// contract family after checking only signature, fee and nonce. Only the
	// families a peer may legitimately relay are admitted, and the check runs
	// first, before the signature work.
	if !gossipFamilyAllowed(tx.ContractID) {
		return GossipRejected, fmt.Errorf("%w: %q", ErrGossipContractFamily, tx.ContractID)
	}

	if gv.sig != nil {
		if err := gv.sig.Verify(stx); err != nil {
			return GossipRejected, fmt.Errorf("signature verification failed: %w", err)
		}
	}
	if tx.Fee < gv.cfg.MinFee {
		return GossipRejected, fmt.Errorf("fee below floor: got %.8f, min %.8f", tx.Fee, gv.cfg.MinFee)
	}
	// The fields TxValidator.Validate checks without reading any
	// state are checked here, before the state checks, so that every refusal
	// after this point depends only on this node's state.
	if err := gossipTxShape(tx); err != nil {
		return GossipRejected, err
	}

	gv.txv.Sync(pool, tx.Sender)
	expected := gv.txv.PendingNonce(tx.Sender)
	if tx.Nonce < expected {
		return GossipRejected, localStateRefusal{fmt.Errorf("nonce too low: expected >= %d, got %d", expected, tx.Nonce)}
	}
	if tx.Nonce > expected+gv.cfg.MaxFutureNonce {
		return GossipRejected, localStateRefusal{fmt.Errorf("nonce too far in future: expected <= %d, got %d", expected+gv.cfg.MaxFutureNonce, tx.Nonce)}
	}

	// Future nonces are quarantined until missing nonces arrive.
	if tx.Nonce > expected {
		gv.quarantineTx(tx, "future nonce")
		return GossipQuarantined, nil
	}

	// Unknown sender, balance, a transaction already held or another one at
	// this nonce, a full pool, admission rules: all of it is this node's state.
	if err := gv.txv.ValidateAndAdd(pool, tx); err != nil {
		return GossipRejected, localStateRefusal{err}
	}
	return GossipAccepted, nil
}

// ErrGossipLocalState marks a gossiped transaction that is well formed and
// correctly signed, but that this node does not admit because of its own state:
// it already holds the transaction or another one at that nonce, the nonce is
// stale or beyond the future window, the sender is unknown here, the balance
// does not cover it, or the pool or an admission rule refused it.
//
// Another honest node can admit the same transaction, and every node
// re-publishes what it admits (TxGossipRelay), signed as itself, so a refusal
// like this says nothing about the peer that sent the copy: the ingress charges
// no penalty for it. It still charges content faults (decoding, family,
// signature, fee floor, malformed fields), which the author alone controls.
var ErrGossipLocalState = errors.New("chain: gossiped transaction refused by this node's state")

// localStateRefusal keeps err's message and its error chain and adds
// ErrGossipLocalState to it.
type localStateRefusal struct{ err error }

func (e localStateRefusal) Error() string   { return e.err.Error() }
func (e localStateRefusal) Unwrap() []error { return []error{ErrGossipLocalState, e.err} }

// MarkLocalState returns err, with the same message, marked as a refusal by
// this node's state (ErrGossipLocalState). nil stays nil.
func MarkLocalState(err error) error {
	if err == nil {
		return nil
	}
	return localStateRefusal{err}
}

// gossipTxShape checks the fields TxValidator.Validate checks without reading
// any state, with the same messages.
func gossipTxShape(tx *mempool.Tx) error {
	switch {
	case tx.Sender == "":
		return fmt.Errorf("empty sender")
	case tx.Recipient == "":
		return fmt.Errorf("empty recipient")
	case tx.Amount < 0:
		return fmt.Errorf("negative amount")
	case tx.Fee < 0:
		return fmt.Errorf("negative fee")
	}
	return nil
}

func (gv *GossipValidator) quarantineTx(tx *mempool.Tx, reason string) {
	gv.mu.Lock()
	defer gv.mu.Unlock()
	if len(gv.quarantine) >= gv.cfg.MaxQuarantine {
		// best-effort eviction of one arbitrary entry
		for id := range gv.quarantine {
			delete(gv.quarantine, id)
			break
		}
	}
	now := time.Now()
	gv.quarantine[tx.ID] = QuarantineEntry{
		TxID:       tx.ID,
		Sender:     tx.Sender,
		Reason:     reason,
		ReceivedAt: now,
		RetryAfter: now.Add(gv.cfg.QuarantineTTL),
	}
}

// QuarantineSize returns number of quarantined txs.
func (gv *GossipValidator) QuarantineSize() int {
	gv.mu.RLock()
	defer gv.mu.RUnlock()
	return len(gv.quarantine)
}

// QuarantineEntries returns a snapshot of quarantine entries.
func (gv *GossipValidator) QuarantineEntries() []QuarantineEntry {
	gv.mu.RLock()
	defer gv.mu.RUnlock()
	out := make([]QuarantineEntry, 0, len(gv.quarantine))
	for _, e := range gv.quarantine {
		out = append(out, e)
	}
	return out
}

// PurgeExpired removes expired quarantine entries.
func (gv *GossipValidator) PurgeExpired() int {
	gv.mu.Lock()
	defer gv.mu.Unlock()
	now := time.Now()
	removed := 0
	for id, e := range gv.quarantine {
		if now.After(e.RetryAfter) {
			delete(gv.quarantine, id)
			removed++
		}
	}
	return removed
}

// ErrGossipContractFamily refuses a gossiped tx whose contract family is not
// relayed by peers.
var ErrGossipContractFamily = errors.New("chain: contract family not admitted by tx gossip")

// gossipFamilyAllowed lists the families a peer may relay: plain and signed
// wallet transfers and signed task actions. Mining rewards are produced only
// by the producer's own driver, and every other family has its own signed
// HTTP route.
func gossipFamilyAllowed(contractID string) bool {
	switch contractID {
	case "", WalletTransferContractID, TaskContractID:
		return true
	}
	return false
}
