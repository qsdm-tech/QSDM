package main

// A restore of a REAL chain copy, as main() and the HL1 replay stack restore
// it at boot: the journal, the accounts and enrollment snapshot pair (the
// pair must reproduce the tip's state root) and the task/stream/recovery
// replay of every block. It runs only when HL2_REALCHAIN_DIR names a COPY of
// a state directory (qsdm_chain.ndjson, qsdm_accounts.json,
// qsdm_enrollment.json, qsdm_governance.json); it prints a summary line
// "HL2_REALCHAIN_SUMMARY {json}" with no secret (heights, hashes, roots and
// counts only), so two builds can be compared byte for byte.
//
// This file uses no Proof-of-Entanglement API, so the same file runs on the
// deployed HL2 source as the reference.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
)

type hl2RealChainSummary struct {
	Label          string `json:"label"`
	Blocks         int    `json:"blocks"`
	FirstHeight    uint64 `json:"first_height"`
	TipHeight      uint64 `json:"tip_height"`
	TipHash        string `json:"tip_hash"`
	TipStateRoot   string `json:"tip_state_root"`
	RestoredRoot   string `json:"restored_state_root"`
	ProducerTip    uint64 `json:"producer_tip"`
	ProducerHash   string `json:"producer_tip_hash"`
	AccountsSHA256 string `json:"accounts_after_restore_sha256"`
	Txs            int    `json:"txs"`
	WalletTxs      int    `json:"wallet_transfers"`
}

// hl2RealChainSettings are the consensus settings the Sep-02 production
// config used (a rehearsal follower core.toml): signed
// consensus off; task actions, tx content roots and enrollment state roots
// from 625000.
func hl2RealChainSettings() *config.Config {
	return &config.Config{
		TaskActionSignatureActivationHeight: 625000,
		TxContentRootActivationHeight:       625000,
		EnrollmentStateRootActivationHeight: 625000,
	}
}

// hl2RestoreRealChain restores dir (a copy) and returns the stack, the blocks
// and the summary. Every failure is fatal.
func hl2RestoreRealChain(t *testing.T, dir, label string) (*hl1ReplayStack, []*chain.Block, hl2RealChainSummary) {
	t.Helper()
	return hl2RestoreRealChainWith(t, dir, label, hl2RealChainSettings())
}

// hl2RestoreRealChainWith is hl2RestoreRealChain under the given settings.
func hl2RestoreRealChainWith(t *testing.T, dir, label string, settings *config.Config) (*hl1ReplayStack, []*chain.Block, hl2RealChainSummary) {
	t.Helper()
	debug.FreeOSMemory()
	hl1ReplayConsensusSettings(settings)
	blocks, err := chain.LoadChainNDJSON(filepath.Join(dir, hl1JournalName))
	if err != nil {
		t.Fatalf("load journal: %v", err)
	}
	if len(blocks) == 0 {
		t.Fatal("empty journal")
	}
	if _, dropped := canonicalPersistedChain(blocks); dropped != 0 {
		t.Fatalf("the journal copy is forked (%d blocks off the canonical chain)", dropped)
	}
	st, err := hl1NewReplayStack(dir, nil, nil, nil, logging.NewSilentLogger())
	if err != nil {
		t.Fatal(err)
	}
	// No receipts path: the 1 GB receipts file is not part of the state root.
	if err := st.restore(blocks, nil, filepath.Join(dir, hl1AccountsName), filepath.Join(dir, hl1EnrollmentName),
		filepath.Join(dir, "absent-receipts.ndjson")); err != nil {
		t.Fatalf("restore: %v", err)
	}
	tip := blocks[len(blocks)-1]
	s := hl2RealChainSummary{Label: label, Blocks: len(blocks), FirstHeight: blocks[0].Height, TipHeight: tip.Height,
		TipHash: tip.Hash, TipStateRoot: tip.StateRoot, RestoredRoot: st.v2.StateApplier.StateRoot()}
	if b, ok := st.producer.LatestBlock(); ok {
		s.ProducerTip, s.ProducerHash = b.Height, b.Hash
	}
	acc := filepath.Join(t.TempDir(), "accounts.json")
	if err := st.accounts.Save(acc); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(acc)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	s.AccountsSHA256 = hex.EncodeToString(sum[:])
	for _, b := range blocks {
		s.Txs += len(b.Transactions)
		for _, tx := range b.Transactions {
			if tx != nil && tx.ContractID == chain.WalletTransferContractID {
				s.WalletTxs++
			}
		}
	}
	if s.RestoredRoot != tip.StateRoot || s.ProducerHash != tip.Hash {
		t.Fatalf("restore does not reproduce the tip: %+v", s)
	}
	return st, blocks, s
}

func hl2PrintSummary(t *testing.T, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("HL2_REALCHAIN_SUMMARY %s", data)
	if out := os.Getenv("HL2_REALCHAIN_OUT"); out != "" {
		f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.Write(append(data, '\n')); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHL2RealChainRestore(t *testing.T) {
	dir := os.Getenv("HL2_REALCHAIN_DIR")
	if dir == "" {
		t.Skip("HL2_REALCHAIN_DIR (a copy of a state directory) is not set")
	}
	_, _, s := hl2RestoreRealChain(t, dir, "restore")
	hl2PrintSummary(t, s)
}
