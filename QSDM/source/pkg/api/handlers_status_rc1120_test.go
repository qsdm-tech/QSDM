package api

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// The rc1120 rules posture in consensus_auth: the height the node is configured
// with, and whether the rules govern the next block (like the PoE and PULSE
// fields).
func TestStatus_ReportsRC1120RulesPosture(t *testing.T) {
	h := &Handlers{}
	if info := h.buildConsensusAuthInfo(math.MaxUint64); info.RC1120RulesActivationHeight != 0 || info.RC1120RulesActive {
		t.Fatalf("not configured: %+v", info)
	}
	h.SetConsensusAuthPosture(false, 0, 0, 0, 1_320_000)
	if info := h.buildConsensusAuthInfo(1_319_998); info.RC1120RulesActivationHeight != 1_320_000 || info.RC1120RulesActive {
		t.Fatalf("tip 1,319,998: %+v", info)
	}
	info := h.buildConsensusAuthInfo(1_319_999)
	if !info.RC1120RulesActive {
		t.Fatalf("tip 1,319,999 (the next block, 1,320,000, is governed): %+v", info)
	}
	raw, err := json.Marshal(info)
	if err != nil || !strings.Contains(string(raw), `"rc1120_rules_activation_height":1320000`) ||
		!strings.Contains(string(raw), `"rc1120_rules_active":true`) ||
		!strings.Contains(string(raw), `"rc1120_shadow_refusals":`) ||
		!strings.Contains(string(raw), `"rc1120_shadow_checked":`) {
		t.Fatalf("status JSON: %s %v", raw, err)
	}
	h.SetConsensusAuthPosture(false, 0, 0, 0, 1)
	if info := h.buildConsensusAuthInfo(0); !info.RC1120RulesActive {
		t.Fatalf("height 1 at tip 0: %+v", info)
	}
	h.SetConsensusAuthPosture(false, 0, 0, 0, 0)
	if info := h.buildConsensusAuthInfo(math.MaxUint64); info.RC1120RulesActive || info.RC1120RulesActivationHeight != 0 {
		t.Fatalf("unscheduled: %+v", info)
	}
}

// The shadow counts are the chain's: a block a shadowing producer commits
// below the rc1120 height that the rules would refuse moves the refusals, and
// each block it checks moves the checked count.
func TestStatus_ReportsRC1120ShadowCounts(t *testing.T) {
	h := &Handlers{}
	before := h.buildConsensusAuthInfo(0)
	pool := mempool.New(mempool.DefaultConfig())
	t.Cleanup(pool.Stop)
	accounts := chain.NewAccountStore()
	accounts.Credit(chain.MiningRewardFunderAddress, 1)
	accounts.Credit("alice", 10)
	bp := chain.NewBlockProducer(pool, accounts, chain.DefaultProducerConfig())
	bp.SetRC1120ShadowFrom(1)
	for _, tx := range []*mempool.Tx{
		{ID: "hb-0", Sender: chain.MiningRewardFunderAddress, Recipient: chain.MiningRewardFunderAddress},
		{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1},
		{ID: "hb-1", Sender: chain.MiningRewardFunderAddress, Recipient: chain.MiningRewardFunderAddress, Nonce: 1},
	} {
		tx.AddedAt = time.Now()
		if err := pool.Add(tx); err != nil {
			t.Fatal(err)
		}
		if _, err := bp.ProduceBlock(); err != nil {
			t.Fatal(err)
		}
	}
	after := h.buildConsensusAuthInfo(2)
	if d := after.RC1120ShadowRefusals - before.RC1120ShadowRefusals; d != 1 {
		t.Fatalf("refusals moved by %d, want 1", d)
	}
	if d := after.RC1120ShadowChecked - before.RC1120ShadowChecked; d != 2 {
		t.Fatalf("checked moved by %d, want 2", d)
	}
}

// The route: GET /api/v1/status through the server's real middleware and mux
// (SetupTestHandler), with the rc1120 height from the server's config, carries
// the four rc1120 fields in consensus_auth next to every earlier field (the
// release kit compares that object before and after a switch).
func TestStatusRoute_CarriesTheRC1120Fields(t *testing.T) {
	logger := logging.NewLogger(filepath.Join(t.TempDir(), "api.log"), false)
	t.Cleanup(func() { _ = logger.Close() })
	server, err := NewServer(&config.Config{JWTHMACSecret: strings.Repeat("s", 32), RC1120RulesActivationHeight: 1_320_000},
		logger, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	server.SetChainTipSource(func() uint64 { return 1_319_999 })
	h := server.SetupTestHandler()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/status", nil)
	req.RemoteAddr = "198.51.100.7:4000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/status: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		ChainTip      uint64                     `json:"chain_tip"`
		ConsensusAuth map[string]json.RawMessage `json:"consensus_auth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	ca := body.ConsensusAuth
	if body.ChainTip != 1_319_999 || string(ca["rc1120_rules_activation_height"]) != "1320000" ||
		string(ca["rc1120_rules_active"]) != "true" {
		t.Fatalf("tip %d, consensus_auth %s", body.ChainTip, rec.Body.String())
	}
	for _, key := range []string{"rc1120_shadow_refusals", "rc1120_shadow_checked"} {
		var n uint64
		if err := json.Unmarshal(ca[key], &n); err != nil {
			t.Fatalf("%s: %q is not a count: %v", key, ca[key], err)
		}
	}
	for _, key := range []string{"signed_consensus_supported", "require_signed_votes", "signed_message_activation_height",
		"signed_consensus_active", "unsigned_consensus_traffic_accepted", "task_action_signature_activation_height",
		"task_action_signatures_active", "tx_content_root_activation_height", "tx_content_root_active",
		"poe_activation_height", "poe_active", "edge_relay_only_activation_height", "edge_relay_only_active",
		"pulse_activation_height", "pulse_active", "ed25519_tx_accepted", "stream_ed25519_retirement_height",
		"stream_ed25519_session_keys_retired", "qsdm20_activation_height", "qsdm20_active"} {
		if _, ok := ca[key]; !ok {
			t.Fatalf("consensus_auth lost %s", key)
		}
	}
	if len(ca) != 24 {
		t.Fatalf("consensus_auth has %d fields, want 24 (20 earlier + 4 rc1120)", len(ca))
	}
}
