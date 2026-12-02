package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
)

func clearNetworkRewardsEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "QSDM_NETWORK_REWARDS_OPS_FUND",
		"QSDM_NETWORK_REWARDS_PLAY_FUND", "QSDM_NETWORK_REWARDS_SECURITY_FUND"} {
		t.Setenv(k, "")
	}
}

// installNetworkRewardsForTest installs what networkRewardsConfig resolves for
// cfg, as main does, and switches the rules off after the test.
func installNetworkRewardsForTest(t *testing.T, cfg *config.Config) chain.NetworkRewardsConfig {
	t.Helper()
	nr, err := networkRewardsConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.SetNetworkRewards(nr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{}) })
	return nr
}

func TestNetworkRewardsWiringConfigAndMetrics(t *testing.T) {
	clearNetworkRewardsEnv(t)
	ops, play, sec := strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32)
	cfg := &config.Config{NetworkRewardsActivationHeight: 7, NetworkRewardsOpsFund: ops,
		NetworkRewardsPlayFund: play, NetworkRewardsSecurityFund: sec}
	if got := installNetworkRewardsForTest(t, cfg); got != (chain.NetworkRewardsConfig{ActivationHeight: 7, OpsFund: ops, PlayFund: play, SecurityFund: sec}) {
		t.Fatalf("config mapping %+v", got)
	}
	accounts := chain.NewAccountStore()
	accounts.Credit(ops, 12.5)
	accounts.Credit(play, 3)
	accounts.Credit(sec, 100_000)
	got := map[string]float64{}
	for _, m := range networkRewardsMetricsCollector(accounts, nil)() {
		got[m.Name] = m.Value
	}
	want := map[string]float64{
		"qsdm_network_rewards_activation_height":          7,
		"qsdm_network_rewards_block_reward_dust":          0, // no tip: height 0 (genesis) pays nothing
		"qsdm_network_rewards_ops_fund_balance_cell":      12.5,
		"qsdm_network_rewards_play_fund_balance_cell":     3,
		"qsdm_network_rewards_security_fund_balance_cell": 100_000,
		"qsdm_network_rewards_security_fund_at_ceiling":   1,
	}
	for k, v := range want {
		if g, ok := got[k]; !ok || g != v {
			t.Fatalf("%s = %v (present %v), want %v", k, g, ok, v)
		}
	}
	// A fund address the chain cannot use refuses the boot (main calls
	// fatalRestore on this error, exit 78).
	cfg.NetworkRewardsSecurityFund = strings.Repeat("C3", 32)
	bad, err := networkRewardsConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := chain.SetNetworkRewards(bad); err == nil {
		t.Fatal("an upper-case security fund was accepted")
	}
}

// rc1119: the network-rewards values are built into the binary, like the PULSE
// height, so a node that keeps an old config (an upgrade does not rewrite it)
// still agrees with the network. The rules for what an operator sets.
func TestNetworkRewardsWiringPublishedDefaults(t *testing.T) {
	clearNetworkRewardsEnv(t)
	pub := config.PublishedNetworkRewards()
	want := chain.NetworkRewardsConfig{ActivationHeight: 1_210_000,
		OpsFund:      "13d786706accfbe77c5ddf6fc6757e1cca07bd01aff0cad3dcf9411d92cf11c9",
		PlayFund:     "b8fcf6a1f352aacd5b6abf03b77c499ca9b110905809a86f631c6c72eb525dff",
		SecurityFund: "4146b9a5cdb287c46c1ce67f6e377af7d5bc0c5f83cbef7403f0346b5433e301"}
	explicit := &config.Config{NetworkRewardsActivationHeight: pub.ActivationHeight, NetworkRewardsOpsFund: pub.OpsFund,
		NetworkRewardsPlayFund: pub.PlayFund, NetworkRewardsSecurityFund: pub.SecurityFund}

	// None of the four set: the published values; set to the same values: the same.
	for name, cfg := range map[string]*config.Config{"unset": {}, "nil config": nil, "explicit, equal": explicit} {
		got, err := networkRewardsConfig(cfg)
		if err != nil || got != want {
			t.Fatalf("%s: %+v %v, want the published values %+v", name, got, err, want)
		}
	}
	for k, v := range map[string]string{"QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT": "1210000", "QSDM_NETWORK_REWARDS_OPS_FUND": pub.OpsFund,
		"QSDM_NETWORK_REWARDS_PLAY_FUND": pub.PlayFund, "QSDM_NETWORK_REWARDS_SECURITY_FUND": pub.SecurityFund} {
		t.Setenv(k, v)
	}
	if got, err := networkRewardsConfig(&config.Config{}); err != nil || got != want {
		t.Fatalf("environment, equal: %+v %v", got, err)
	}
	clearNetworkRewardsEnv(t)

	// Other values, all four: allowed (the boot line warns, TestNetworkRewardsBootLine).
	other := &config.Config{NetworkRewardsActivationHeight: 1_300_000, NetworkRewardsOpsFund: strings.Repeat("a1", 32),
		NetworkRewardsPlayFund: strings.Repeat("b2", 32), NetworkRewardsSecurityFund: strings.Repeat("c3", 32)}
	if got, err := networkRewardsConfig(other); err != nil || got.ActivationHeight != 1_300_000 || got.OpsFund != other.NetworkRewardsOpsFund {
		t.Fatalf("other values: %+v %v", got, err)
	}

	// Some but not all of the four, in the file or the environment: refused.
	for mask := 1; mask < 15; mask++ {
		cfg := &config.Config{}
		if mask&1 != 0 {
			cfg.NetworkRewardsActivationHeight = pub.ActivationHeight
		}
		if mask&2 != 0 {
			cfg.NetworkRewardsOpsFund = pub.OpsFund
		}
		if mask&4 != 0 {
			cfg.NetworkRewardsPlayFund = pub.PlayFund
		}
		if mask&8 != 0 {
			cfg.NetworkRewardsSecurityFund = pub.SecurityFund
		}
		if _, err := networkRewardsConfig(cfg); !errors.Is(err, config.ErrNetworkRewardsPartial) {
			t.Fatalf("partial setting %04b: %v, want ErrNetworkRewardsPartial", mask, err)
		}
	}
	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "1300000")
	if _, err := networkRewardsConfig(&config.Config{}); !errors.Is(err, config.ErrNetworkRewardsPartial) {
		t.Fatalf("a height alone in the environment: %v", err)
	}
	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "1,210,000")
	if _, err := networkRewardsConfig(explicit); err == nil || !strings.Contains(err.Error(), "not a block height") {
		t.Fatalf("an unreadable height in the environment: %v", err)
	}
}

// The boot line: the published values give the same fingerprint (and no
// warning) whether they come from the binary or are set explicitly; other
// values add a warning that names both fingerprints.
func TestNetworkRewardsBootLine(t *testing.T) {
	clearNetworkRewardsEnv(t)
	t.Setenv("QSDM_LOG_STDOUT", "0")
	pub := config.PublishedNetworkRewards()
	bootLine := func(cfg *config.Config) (info map[string]any, warn string) {
		t.Helper()
		installNetworkRewardsForTest(t, cfg)
		path := filepath.Join(t.TempDir(), "boot.log")
		l := logging.NewLogger(path, true)
		logNetworkRewards(l)
		_ = l.Close()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, ln := range strings.Split(string(raw), "\n") {
			i := strings.Index(ln, "{")
			if i < 0 {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal([]byte(ln[i:]), &m); err != nil {
				t.Fatalf("log line %q: %v", ln, err)
			}
			switch m["level"] {
			case "INFO":
				info = m
			case "WARN":
				warn = ln
			}
		}
		if info == nil {
			t.Fatalf("no boot line in %q", raw)
		}
		return info, warn
	}
	builtIn, warn := bootLine(&config.Config{})
	if warn != "" {
		t.Fatalf("the built-in values warned: %s", warn)
	}
	explicit, warn := bootLine(&config.Config{NetworkRewardsActivationHeight: pub.ActivationHeight, NetworkRewardsOpsFund: pub.OpsFund,
		NetworkRewardsPlayFund: pub.PlayFund, NetworkRewardsSecurityFund: pub.SecurityFund})
	if warn != "" {
		t.Fatalf("the published values set explicitly warned: %s", warn)
	}
	fp := chain.NetworkRewardsFingerprintOf(chainNetworkRewards(pub))
	for name, m := range map[string]map[string]any{"built in": builtIn, "explicit": explicit} {
		if m["fingerprint"] != fp || m["published_values"] != true || m["from_height"] != float64(1_210_000) {
			t.Fatalf("%s boot line: fingerprint %v (want %s) published %v from %v", name, m["fingerprint"], fp, m["published_values"], m["from_height"])
		}
	}
	other, warn := bootLine(&config.Config{NetworkRewardsActivationHeight: pub.ActivationHeight, NetworkRewardsOpsFund: strings.Repeat("a1", 32),
		NetworkRewardsPlayFund: pub.PlayFund, NetworkRewardsSecurityFund: pub.SecurityFund})
	if other["fingerprint"] == fp || other["published_values"] != false {
		t.Fatalf("other values: boot line %v", other)
	}
	if !strings.Contains(warn, "differ from the values published") || !strings.Contains(warn, fp) ||
		!strings.Contains(warn, other["fingerprint"].(string)) {
		t.Fatalf("other values: warning %q", warn)
	}
}

// A partial setting refuses the boot with exit 78, as a bad fund address does;
// the replay path is pinned to main's (TestHL1ReplayConsensusSettingsMatchMain).
// With none set the replay installs the published values, as main does.
func TestNetworkRewardsReplaySettings(t *testing.T) {
	clearNetworkRewardsEnv(t)
	base := rc1113LoadCfg(t, "[consensus]\n")
	t.Cleanup(func() {
		hl1ReplayConsensusSettings(base)
		_ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{})
	})
	hl1ReplayConsensusSettings(base)
	if got := chain.NetworkRewardsFingerprint(); got != chain.NetworkRewardsFingerprintOf(chainNetworkRewards(config.PublishedNetworkRewards())) {
		t.Fatalf("an unset config installed fingerprint %q, not the published one", got)
	}
	if legacymining.ExitFatalRestore != 78 {
		t.Fatalf("ExitFatalRestore is %d, not 78", legacymining.ExitFatalRestore)
	}
	for name, toml := range map[string]string{
		"height alone":     "[consensus]\nnetwork_rewards_activation_height = 1210000\n",
		"funds alone":      "[consensus]\nnetwork_rewards_ops_fund = \"" + config.NetworkRewardsDefaultOpsFund + "\"\n",
		"bad fund address": "[consensus]\nnetwork_rewards_activation_height = 1210000\nnetwork_rewards_ops_fund = \"x\"\nnetwork_rewards_play_fund = \"y\"\nnetwork_rewards_security_fund = \"z\"\n",
	} {
		cfg := rc1113LoadCfg(t, toml)
		if code := hl1CatchExit(t, func() { hl1ReplayConsensusSettings(cfg) }); code != legacymining.ExitFatalRestore {
			t.Fatalf("%s: exit %d, want 78", name, code)
		}
	}
}

// Below the published height nothing changes: the schedule, the cumulative
// emission and the owner cap are the old ones; the split starts at 1,210,000.
func TestNetworkRewardsDefaultsChangeNothingBelowTheHeight(t *testing.T) {
	clearNetworkRewardsEnv(t)
	installNetworkRewardsForTest(t, &config.Config{})
	s := chain.DefaultEmissionSchedule()
	for _, h := range []uint64{1, 500_000, 1_153_284, 1_209_999} {
		if chain.NetworkRewardsActiveAt(h) || s.RewardDustAt(h) != s.BlockRewardDust(h) ||
			s.CumulativeDustAt(h) != s.CumulativeEmittedDust(h) || chain.OwnerCapCountedCell(h, 3.56490987) != 3.56490987 {
			t.Fatalf("height %d changed under the published defaults", h)
		}
	}
	if !chain.NetworkRewardsActiveAt(1_210_000) || s.RewardDustAt(1_210_000) != chain.NetworkRewardsBlockRewardDust {
		t.Fatal("the rules do not start at 1,210,000")
	}
}
