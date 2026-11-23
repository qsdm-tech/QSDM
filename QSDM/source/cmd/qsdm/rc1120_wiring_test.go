package main

// rc1120 wiring: the one rc1120 rules height reaches the chain from the node's config on both paths that apply
// consensus settings (the live boot in main() and the hl1 replay, which snapshot import shares). Unset, it is the
// release default 1,320,000.

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
	"github.com/blackbeardONE/QSDM/pkg/monitoring"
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
	got := chain.RC1120RulesHeight()
	if got != config.RC1120RulesDefaultActivationHeight {
		t.Fatalf("unset: chain height %d, want the release default %d", got, config.RC1120RulesDefaultActivationHeight)
	}
	if got != 1_320_000 {
		t.Fatalf("unset: chain height %d, want 1320000", got)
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

// The release kit reads the producer's boot line "rc1120 rules: activation height set" (from_height 1320000): main()
// prints it once, right after it sets the height, with the same config value.
func TestRC1120RulesBootLineInMain(t *testing.T) {
	src := rc1113MainSource(t)
	const want = "\tchain.SetRC1120RulesHeight(cfg.RC1120RulesActivationHeight)\n" +
		"\tif cfg.RC1120RulesActivationHeight > 0 {\n" +
		"\t\tlogger.Info(\"rc1120 rules: activation height set\", \"from_height\", cfg.RC1120RulesActivationHeight,\n"
	if strings.Count(src, want) != 1 || strings.Count(src, "rc1120 rules: activation height set") != 1 {
		t.Fatal("main.go does not print the rc1120 boot line once, with from_height from the config, right after it sets the height")
	}
}

// Shadow mode starts at the boot tip + 1, so the restored history is never counted; with no restored chain it is off
// (a sync from genesis would count the old history's known exceptions).
func TestRC1120ShadowStartIsTheBootTipPlusOne(t *testing.T) {
	t.Cleanup(func() { chain.SetRC1120RulesHeight(0) })
	for _, c := range []struct {
		tip  *chain.Block
		want uint64
	}{{nil, 0}, {&chain.Block{Height: 0}, 1}, {&chain.Block{Height: 1_175_157}, 1_175_158}} {
		if got := rc1120ShadowStart(c.tip); got != c.want {
			t.Fatalf("tip %+v: shadow from %d, want %d", c.tip, got, c.want)
		}
	}
	chain.SetRC1120RulesHeight(1_320_000)
	for from, want := range map[uint64]string{
		0:         "off until the next start",
		1_175_158: "checking new blocks",
		1_320_000: "nothing to check",
	} {
		if got := rc1120ShadowState(from); !strings.HasPrefix(got, want) {
			t.Fatalf("from %d: %q, want %q...", from, got, want)
		}
	}
}

// main() starts shadow mode on the live producer once, from the restored tip, after the restore and before anything
// can append a block (the block propagator, the genesis seal, the driver, the HTTPS sync), and registers its metrics.
func TestRC1120ShadowSetInMainAfterTheRestore(t *testing.T) {
	src := rc1113MainSource(t)
	const set = "adminProducer.SetRC1120ShadowFrom(rc1120ShadowStart(journalTip))"
	if n := strings.Count(src, "SetRC1120ShadowFrom("); n != 1 || strings.Count(src, set) != 1 {
		t.Fatalf("main.go calls SetRC1120ShadowFrom %d times, want once as %q", n, set)
	}
	at := strings.Index(src, set)
	tip := strings.Index(src, "journalTip = tip")
	for _, later := range []string{"blockPropagator = bp", "// Single-validator genesis seal", "hl1OpenChainJournal("} {
		if i := strings.Index(src, later); tip < 0 || at < tip || i < 0 || at > i {
			t.Fatalf("SetRC1120ShadowFrom at %d is not after the restored tip (%d) and before %q (%d)", at, tip, later, i)
		}
	}
	if strings.Count(src, `RegisterCollector("rc1120", rc1120MetricsCollector(adminProducer))`) != 1 {
		t.Fatal("main.go does not register the rc1120 metrics collector once")
	}
}

func rc1120MetricsByKey(ms []monitoring.Metric) map[string]float64 {
	out := make(map[string]float64)
	for _, m := range ms {
		out[m.Name+"{"+m.Labels["rule"]+"}"] = m.Value
	}
	return out
}

// The collector exports the rules height, the shadow-from height and the shadow counts, one refusals series per rule
// (zero included); a refused block below the rules height moves the counts and is still appended.
func TestRC1120MetricsCollector(t *testing.T) {
	chain.SetRC1120RulesHeight(1_320_000)
	t.Cleanup(func() { chain.SetRC1120RulesHeight(0) })
	pool := mempool.New(mempool.DefaultConfig())
	t.Cleanup(pool.Stop)
	accounts := chain.NewAccountStore()
	accounts.Credit(chain.MiningRewardFunderAddress, 1)
	accounts.Credit("alice", 10)
	bp := chain.NewBlockProducer(pool, accounts, chain.DefaultProducerConfig())
	bp.SetRC1120ShadowFrom(1)
	collect := rc1120MetricsCollector(bp)
	before := rc1120MetricsByKey(collect())

	for _, tx := range []*mempool.Tx{
		{ID: "hb", Sender: chain.MiningRewardFunderAddress, Recipient: chain.MiningRewardFunderAddress},
		{ID: "alice-pays", Sender: "alice", Recipient: "bob", Amount: 1},
	} {
		tx.AddedAt = time.Now()
		if err := pool.Add(tx); err != nil {
			t.Fatal(err)
		}
		if _, err := bp.ProduceBlock(); err != nil {
			t.Fatal(err)
		}
	}
	ms := collect()
	after := rc1120MetricsByKey(ms)
	if after["qsdm_rc1120_rules_activation_height{}"] != 1_320_000 || after["qsdm_rc1120_shadow_from_height{}"] != 1 {
		t.Fatalf("gauges: %v", after)
	}
	for key, want := range map[string]float64{
		"qsdm_rc1120_shadow_blocks_checked_total{}":    1,
		"qsdm_rc1120_shadow_blocks_refused_total{}":    1,
		"qsdm_rc1120_shadow_refusals_total{tx_family}": 1,
		"qsdm_rc1120_shadow_refusals_total{issuance}":  0,
	} {
		if got := after[key] - before[key]; got != want {
			t.Fatalf("%s moved by %v, want %v", key, got, want)
		}
	}
	series := 0
	for _, m := range ms {
		if m.Name == "qsdm_rc1120_shadow_refusals_total" {
			series++
		}
	}
	if series != len(chain.RC1120RuleNames()) {
		t.Fatalf("%d refusal series, want one per rule (%d)", series, len(chain.RC1120RuleNames()))
	}
	if acc, ok := accounts.Get("bob"); !ok || acc.Balance != 1 {
		t.Fatal("shadow mode refused the block")
	}
}
