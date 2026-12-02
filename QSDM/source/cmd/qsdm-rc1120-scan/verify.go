package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/edgepool"
	"github.com/blackbeardONE/QSDM/pkg/governance/chainparams"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/mining/slashing"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
	"github.com/blackbeardONE/QSDM/pkg/wallet"
)

// Stateless per-block and per-transaction checks shared by fetch and check.
// Each one is the follower's own function where one is exported
// (chain.ComputeBlockHash, chain.ValidateTransitionBlock, the family
// verifiers), so a pass here is what a follower's replay would accept.

// decodeBlock decodes one journal line or API block (chain.Block JSON).
func decodeBlock(raw []byte) (*chain.Block, error) {
	blk := &chain.Block{}
	if err := json.Unmarshal(raw, blk); err != nil {
		return nil, err
	}
	return blk, nil
}

// blockAuth is the stateless verdict on one block: its hash is its contents'
// hash, and the producer schedule and signature check passes
// (chain.ValidateTransitionBlock, as a follower under the transition runs it).
type blockAuth struct {
	hashOK  bool
	authErr error
}

func authenticate(epochs []producerpolicy.Epoch, blk *chain.Block) blockAuth {
	a := blockAuth{hashOK: chain.ComputeBlockHash(blk) == blk.Hash}
	if !a.hashOK {
		a.authErr = errors.New("not checked: the block hash does not match its contents")
		return a
	}
	a.authErr = chain.ValidateTransitionBlock(epochs, blk)
	return a
}

// linkErr checks that blk extends prev (nil: blk is the first block read;
// then only genesis is checked: height 0 must have no prev hash).
func linkErr(prev, blk *chain.Block) error {
	if prev == nil {
		if blk.Height == 0 && blk.PrevHash != "" {
			return fmt.Errorf("genesis block has prev_hash %q", blk.PrevHash)
		}
		return nil
	}
	if blk.Height != prev.Height+1 {
		return fmt.Errorf("height %d follows height %d", blk.Height, prev.Height)
	}
	if blk.PrevHash != prev.Hash {
		return fmt.Errorf("block %d prev_hash %s is not block %d's hash %s", blk.Height, blk.PrevHash, prev.Height, prev.Hash)
	}
	return nil
}

// Signature families, by contract ID: how a follower's replay authenticates a
// transaction of each.
const (
	famWallet    = "wallet_transfer"  // qsdm/wallet-transfer/v1: the ML-DSA wallet envelope in the payload
	famTask      = "task_action"      // qsdm/tasks/v1: Signature/PublicKey over the canonical action
	famPulse     = "pulse"            // qsdm/pulse/v1: domain-tagged signature
	famEnrollV2  = "enroll_v2"        // qsdm/enroll/v2: the signed envelope
	famEnrollV1  = "enroll_v1"        // qsdm/enroll/v1: unsigned, refused from 200,000
	famStream    = "stream"           // qsdm/streams/v1
	famRecovery  = "recovery_capsule" // qsdm/wallet-recovery/v1
	famReward    = "mining_reward"    // system: no signature (R1/R2 bound it)
	famHeartbeat = "funder_heartbeat" // system: no signature
	famPlain     = "plain_transfer"   // "" other than the heartbeat: no signature (R0 refuses from H)
	famSlash     = "slash"            // unsigned by design, inert live
	famGov       = "gov"              // unsigned by design, inert live
	famUnknown   = "unknown_contract" // no applier: no signature (R0 refuses from H)
	famNull      = "null_transaction" // a JSON null in the block's transaction list
)

// familyNames lists the families in report order.
var familyNames = []string{famWallet, famTask, famPulse, famEnrollV2, famEnrollV1, famStream, famRecovery,
	famReward, famHeartbeat, famPlain, famSlash, famGov, famUnknown, famNull}

// sigVerdict is the family check of one transaction.
type sigVerdict int

const (
	sigNone     sigVerdict = iota // the family carries no signature
	sigOK                         // the signature verifies (and binds the sender)
	sigUnsigned                   // unsigned where replay allows it (old task actions, enroll v1 below 200,000)
	sigFailed                     // replay would refuse it
)

// familyOf names tx's signature family.
func familyOf(tx *mempool.Tx) string {
	if tx == nil {
		return famNull
	}
	switch tx.ContractID {
	case chain.WalletTransferContractID:
		return famWallet
	case chain.TaskContractID:
		return famTask
	case chain.PulseContractID:
		return famPulse
	case enrollment.SignedContractID:
		return famEnrollV2
	case enrollment.ContractID:
		return famEnrollV1
	case chain.StreamContractID:
		return famStream
	case chain.RecoveryCapsuleContractID:
		return famRecovery
	case chain.MiningRewardContractID:
		return famReward
	case slashing.ContractID:
		return famSlash
	case chainparams.ContractID:
		return famGov
	case "":
		// R0's heartbeat: the funder, to itself, amount and fee exactly 0.
		if tx.Sender == chain.MiningRewardFunderAddress && tx.Recipient == chain.MiningRewardFunderAddress &&
			math.Float64bits(tx.Amount) == 0 && math.Float64bits(tx.Fee) == 0 {
			return famHeartbeat
		}
		return famPlain
	}
	return famUnknown
}

// verifyFamily re-verifies tx's signature as the follower's replay does at
// height (the rc1120 code: the same functions the appliers call). It changes
// nothing.
func verifyFamily(fam string, tx *mempool.Tx, height uint64) (sigVerdict, error) {
	switch fam {
	case famWallet:
		if err := verifyWalletTransfer(tx); err != nil {
			return sigFailed, err
		}
		return sigOK, nil
	case famTask:
		action, err := chain.DecodeTaskActionTx(tx)
		if err != nil {
			return sigFailed, err
		}
		if err := chain.VerifyTaskActionSignature(action, tx.Signature, tx.PublicKey, height); err != nil {
			return sigFailed, err
		}
		if tx.Signature == "" || tx.PublicKey == "" {
			return sigUnsigned, nil
		}
		return sigOK, nil
	case famPulse:
		if _, err := chain.DecodePulseTx(tx); err != nil {
			return sigFailed, err
		}
		return sigOK, nil
	case famEnrollV2:
		if err := enrollment.VerifySignedTransaction(tx); err != nil {
			return sigFailed, err
		}
		return sigOK, nil
	case famEnrollV1:
		if height >= enrollment.SignedContractActivationHeight {
			return sigFailed, fmt.Errorf("%w at height %d", enrollment.ErrLegacyContractDisabled, height)
		}
		return sigUnsigned, nil
	case famStream:
		if err := chain.VerifyStreamActionTx(tx); err != nil {
			return sigFailed, err
		}
		return sigOK, nil
	case famRecovery:
		if err := chain.VerifyRecoveryCapsuleTx(tx); err != nil {
			return sigFailed, err
		}
		return sigOK, nil
	}
	return sigNone, nil
}

// verifyWalletTransfer is the authentication half of
// chain.ApplyWalletTransferTx: the strictly decoded envelope, its ML-DSA-87
// signature and sender binding (wallet.VerifyTransactionData), and the
// envelope's fields bound to the transaction's. TestWalletVerifyMatchesApply
// pins it against chain.ApplyWalletTransferTx.
func verifyWalletTransfer(tx *mempool.Tx) error {
	if tx == nil || tx.ContractID != chain.WalletTransferContractID {
		return errors.New("not a wallet transfer")
	}
	var env wallet.TransactionData
	dec := json.NewDecoder(bytes.NewReader(tx.Payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return fmt.Errorf("decode wallet transfer envelope: %w", err)
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("wallet transfer envelope has trailing JSON")
		}
		return fmt.Errorf("decode wallet transfer trailing data: %w", err)
	}
	if err := wallet.VerifyTransactionData(env); err != nil {
		return fmt.Errorf("verify wallet transfer envelope: %w", err)
	}
	if env.ID != tx.ID || env.Sender != tx.Sender || env.Recipient != tx.Recipient ||
		env.Amount != tx.Amount || env.Fee != tx.Fee || env.Nonce-1 != tx.Nonce ||
		env.Signature != tx.Signature || env.PublicKey != tx.PublicKey {
		return errors.New("wallet transfer envelope does not match transaction fields")
	}
	return nil
}

// pooledSettlement reports whether a task action carries a pooled Relay
// settlement: its action payload names the source the chain settles
// (edgepool.SettlementProofSource, compared as validateTaskSubmissionPolicyLocked
// compares it). mention reports that source string anywhere in the raw
// transaction payload, in any case and any contract.
func pooledSettlement(tx *mempool.Tx) (settlement, mention bool) {
	if tx == nil {
		return false, false
	}
	mention = bytes.Contains(bytes.ToLower(tx.Payload), []byte(edgepool.SettlementProofSource))
	if tx.ContractID != chain.TaskContractID {
		return false, mention
	}
	action, err := chain.DecodeTaskActionTx(tx)
	if err != nil {
		return false, mention
	}
	var env struct {
		Source string `json:"source"`
	}
	if json.Unmarshal([]byte(action.Payload), &env) != nil {
		return false, mention
	}
	return strings.ToLower(strings.TrimSpace(env.Source)) == edgepool.SettlementProofSource, mention
}
