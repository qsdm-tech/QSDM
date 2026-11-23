package main

// rc1120 wiring: the one rc1120 rules height reaches the chain from the node's config on both paths that apply
// consensus settings (the live boot in main() and the hl1 replay, which snapshot import shares). The release default
// stays 0 (never) until the height is chosen.

import (
	"regexp"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
)

func TestRC1120RulesHeightReachesChainThroughReplaySettings(t *testing.T) {
	base := rc1113LoadCfg(t, "[consensus]\n")
	t.Cleanup(func() { hl1ReplayConsensusSettings(base); chain.SetRC1120RulesHeight(0) })

	cfg := rc1113LoadCfg(t, "[consensus]\nrc1120_rules_activation_height = 1300000\n")
	hl1ReplayConsensusSettings(cfg)
	if got := chain.RC1120RulesHeight(); got != 1300000 {
		t.Fatalf("config key: chain height %d, want 1300000", got)
	}
	if !chain.IssuanceRuleActiveAt(1300000) || chain.IssuanceRuleActiveAt(1299999) {
		t.Fatal("the issuance rule does not follow the rc1120 height")
	}

	t.Setenv("QSDM_RC1120_RULES_ACTIVATION_HEIGHT", "1310000")
	chain.SetRC1120RulesHeight(0)
	hl1ReplayConsensusSettings(rc1113LoadCfg(t, "[consensus]\n"))
	if got := chain.RC1120RulesHeight(); got != 1310000 {
		t.Fatalf("env: chain height %d, want 1310000", got)
	}

	t.Setenv("QSDM_RC1120_RULES_ACTIVATION_HEIGHT", "")
	chain.SetRC1120RulesHeight(77)
	hl1ReplayConsensusSettings(rc1113LoadCfg(t, "[consensus]\n"))
	if got := chain.RC1120RulesHeight(); got != config.RC1120RulesDefaultActivationHeight {
		t.Fatalf("unset: chain height %d, want the release default %d", got, config.RC1120RulesDefaultActivationHeight)
	}
}

// main() passes the config value itself to the chain (not a constant, not another field), exactly once, before the
// chain starts appending.
func TestRC1120RulesHeightSetInMainFromConfig(t *testing.T) {
	src := rc1113MainSource(t)
	calls := regexp.MustCompile(`chain\.SetRC1120RulesHeight\(([^)]*)\)`).FindAllStringSubmatch(src, -1)
	if len(calls) != 1 {
		t.Fatalf("main.go calls chain.SetRC1120RulesHeight %d times, want 1", len(calls))
	}
	if arg := strings.TrimSpace(calls[0][1]); arg != "cfg.RC1120RulesActivationHeight" {
		t.Fatalf("main.go passes %q, want cfg.RC1120RulesActivationHeight", arg)
	}
	m := strings.Index(src, "\nfunc main() {")
	set := strings.Index(src, "chain.SetRC1120RulesHeight(")
	prop := strings.Index(src, "blockPropagator = bp")
	if m < 0 || set < m || prop < 0 || set > prop {
		t.Fatalf("SetRC1120RulesHeight is not in main() before the block propagator starts (main %d, set %d, propagator %d)", m, set, prop)
	}
}
