package main

// The real-chain restore (hl2_realchain_test.go) with the PoE activation
// height configured but not reached (shadow mode, as the runsheet's first
// step after the binary swap may set): the restore result must be identical
// to the height-0 restore, the committed-history index is built over the real
// window, and the /api/v1/chain/parents source returns two committed IDs of
// the tip region that pass the rules for the next block.

import (
	"fmt"
	"os"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/poe"
)

func TestHL2PoERealChainRestoreShadow(t *testing.T) {
	dir := os.Getenv("HL2_REALCHAIN_DIR")
	if dir == "" {
		t.Skip("HL2_REALCHAIN_DIR (a copy of a state directory) is not set")
	}
	prev := chain.PoEActivationHeight()
	t.Cleanup(func() { chain.SetPoEActivationHeight(prev) })

	_, _, zero := hl2RestoreRealChain(t, dir, "poe-height-0")
	if chain.PoEActivationHeight() != 0 {
		t.Fatal("hl1ReplayConsensusSettings did not apply poe_activation_height 0")
	}

	settings := hl2RealChainSettings()
	settings.PoEActivationHeight = 999_999_999
	hl1ReplayConsensusSettings(settings)
	if chain.PoEActivationHeight() != 999_999_999 {
		t.Fatal("hl1ReplayConsensusSettings did not apply poe_activation_height")
	}
	// hl2RestoreRealChain applies the height-0 settings again; restore here
	// with the shadow height instead.
	st, blocks, shadow := hl2RestoreRealChainWith(t, dir, "poe-shadow-999999999", settings)
	z, s := zero, shadow
	z.Label, s.Label = "", ""
	if z != s {
		t.Fatalf("restore differs with a configured PoE height:\n  0:      %+v\n  shadow: %+v", zero, shadow)
	}
	tip := blocks[len(blocks)-1]
	ids := st.producer.PoEHistorySize()
	if ids == 0 {
		t.Fatal("the PoE index was not built at RestoreChain with a configured height")
	}
	refs := st.producer.PoEParentCandidates(tip.Height, 2)
	if len(refs) != 2 {
		t.Fatalf("parent candidates at the tip: %+v", refs)
	}
	parents := []string{refs[0].ID, refs[1].ID}
	if err := st.producer.CheckWalletTransferParents("hl2-realchain-probe-0001", parents); err != nil {
		t.Fatalf("CheckWalletTransferParents below activation: %v", err)
	}
	// The same parents under active rules, against this index (a transfer
	// in block tip+1).
	chain.SetPoEActivationHeight(tip.Height + 1)
	if err := st.producer.CheckWalletTransferParents("hl2-realchain-probe-0001", parents); err != nil {
		t.Fatalf("the served parents fail the rules for block %d: %v", tip.Height+1, err)
	}
	if err := st.producer.CheckWalletTransferParents("hl2-realchain-probe-0002", nil); err == nil {
		t.Fatal("a parent-less transfer passes the active rules")
	}
	adm := st.producer.CheckWalletTransferAdmission(&mempool.Tx{ID: "hl2-realchain-probe-0003",
		ContractID: chain.WalletTransferContractID, Payload: []byte(`{}`)})
	if adm == nil {
		t.Fatal("admission accepts a transfer without a valid envelope while the rules are active")
	}
	hl2PrintSummary(t, map[string]any{"label": "poe-shadow-index", "tip_height": tip.Height, "index_ids": ids,
		"window_blocks": poe.ParentWindowBlocks, "parents_at_tip": fmt.Sprint(refs), "restore_identical_to_height_0": true})
}
