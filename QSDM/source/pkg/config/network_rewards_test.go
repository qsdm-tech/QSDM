package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearNetworkRewardsEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "QSDM_NETWORK_REWARDS_OPS_FUND",
		"QSDM_NETWORK_REWARDS_PLAY_FUND", "QSDM_NETWORK_REWARDS_SECURITY_FUND"} {
		t.Setenv(k, "")
	}
}

// The network-rewards rules are consensus rules with one activation height and
// three fund addresses. LoadConfig keeps what the operator set (TOML, YAML,
// the environment over them); NetworkRewardsFor turns it into the setting the
// node runs with, and with nothing set that is the values published with the
// rc1119 release, built into the binary like the PULSE height, so a node that
// keeps an old config agrees with the network.
func TestNetworkRewards_DefaultTOMLYAMLAndEnv(t *testing.T) {
	clearNetworkRewardsEnv(t)
	ops, play, sec := strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32)
	dir := t.TempDir()
	path := filepath.Join(dir, "qsdm.toml")
	if err := os.WriteFile(path, []byte("[consensus]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", path)
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NetworkRewardsActivationHeight != 0 || cfg.NetworkRewardsOpsFund != "" ||
		cfg.NetworkRewardsPlayFund != "" || cfg.NetworkRewardsSecurityFund != "" {
		t.Fatalf("LoadConfig must keep an unset setting unset: %+v", cfg)
	}
	if v, published, err := NetworkRewardsFor(cfg, os.Getenv); err != nil || !published || v != PublishedNetworkRewards() {
		t.Fatalf("nothing set: %+v published=%v %v, want the published values", v, published, err)
	}

	toml := "[consensus]\nnetwork_rewards_activation_height = 1300000\nnetwork_rewards_ops_fund = \"" + ops +
		"\"\nnetwork_rewards_play_fund = \"" + play + "\"\nnetwork_rewards_security_fund = \" " + sec + " \"\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = LoadConfig(); err != nil || cfg.NetworkRewardsActivationHeight != 1_300_000 ||
		cfg.NetworkRewardsOpsFund != ops || cfg.NetworkRewardsPlayFund != play || cfg.NetworkRewardsSecurityFund != sec {
		t.Fatalf("toml keys not read: %+v %v", cfg, err)
	}
	if v, published, err := NetworkRewardsFor(cfg, os.Getenv); err != nil || published ||
		v != (NetworkRewardsValues{1_300_000, ops, play, sec}) {
		t.Fatalf("other values, all four: %+v published=%v %v", v, published, err)
	}

	yamlPath := filepath.Join(dir, "qsdm.yaml")
	yaml := "consensus:\n  network_rewards_activation_height: 1300001\n  network_rewards_ops_fund: \"" + ops + "\"\n"
	if err := os.WriteFile(yamlPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_FILE", yamlPath)
	if cfg, err = LoadConfig(); err != nil || cfg.NetworkRewardsActivationHeight != 1_300_001 || cfg.NetworkRewardsOpsFund != ops {
		t.Fatalf("yaml keys not read: %+v %v", cfg, err)
	}
	if _, _, err := NetworkRewardsFor(cfg, os.Getenv); !errors.Is(err, ErrNetworkRewardsPartial) {
		t.Fatalf("two of the four set: %v, want ErrNetworkRewardsPartial", err)
	}

	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "1300002")
	t.Setenv("QSDM_NETWORK_REWARDS_PLAY_FUND", play)
	t.Setenv("QSDM_NETWORK_REWARDS_SECURITY_FUND", sec)
	if cfg, err = LoadConfig(); err != nil || cfg.NetworkRewardsActivationHeight != 1_300_002 ||
		cfg.NetworkRewardsPlayFund != play || cfg.NetworkRewardsSecurityFund != sec {
		t.Fatalf("env overrides not applied: %+v %v", cfg, err)
	}
	if v, _, err := NetworkRewardsFor(cfg, os.Getenv); err != nil || v != (NetworkRewardsValues{1_300_002, ops, play, sec}) {
		t.Fatalf("the file completed by the environment: %+v %v", v, err)
	}
}

// The values published with rc1119 (owner, 2026-11-20). A change here is a
// change of the network's consensus values and needs a release of its own.
func TestNetworkRewards_PublishedValues(t *testing.T) {
	want := NetworkRewardsValues{ActivationHeight: 1_210_000,
		OpsFund:      "13d786706accfbe77c5ddf6fc6757e1cca07bd01aff0cad3dcf9411d92cf11c9",
		PlayFund:     "b8fcf6a1f352aacd5b6abf03b77c499ca9b110905809a86f631c6c72eb525dff",
		SecurityFund: "4146b9a5cdb287c46c1ce67f6e377af7d5bc0c5f83cbef7403f0346b5433e301"}
	if got := PublishedNetworkRewards(); got != want {
		t.Fatalf("published values %+v, want %+v", got, want)
	}
	if NetworkRewardsDefaultActivationHeight != PulseDefaultActivationHeight {
		t.Fatal("the network rewards and PULSE no longer start at the same height")
	}
}

// The rules for what an operator sets: none is the published values; all four
// are taken as set (published reports whether they are the published ones);
// some but not all refuse; an unreadable height in the environment refuses.
func TestNetworkRewards_Resolve(t *testing.T) {
	pub := PublishedNetworkRewards()
	if v, published, err := ResolveNetworkRewards(NetworkRewardsValues{}); err != nil || !published || v != pub {
		t.Fatalf("none set: %+v %v %v", v, published, err)
	}
	if v, published, err := ResolveNetworkRewards(pub); err != nil || !published || v != pub {
		t.Fatalf("all four set to the published values: %+v %v %v", v, published, err)
	}
	other := NetworkRewardsValues{1_300_000, strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32)}
	if v, published, err := ResolveNetworkRewards(other); err != nil || published || v != other {
		t.Fatalf("all four set to other values: %+v %v %v", v, published, err)
	}
	for mask := 1; mask < 15; mask++ { // every way to set one, two or three of the four
		var set NetworkRewardsValues
		if mask&1 != 0 {
			set.ActivationHeight = pub.ActivationHeight
		}
		if mask&2 != 0 {
			set.OpsFund = pub.OpsFund
		}
		if mask&4 != 0 {
			set.PlayFund = pub.PlayFund
		}
		if mask&8 != 0 {
			set.SecurityFund = pub.SecurityFund
		}
		_, _, err := ResolveNetworkRewards(set)
		if !errors.Is(err, ErrNetworkRewardsPartial) {
			t.Fatalf("partial %04b: %v", mask, err)
		}
		if mask == 1 && !strings.Contains(err.Error(), "set: network_rewards_activation_height; missing: network_rewards_ops_fund, network_rewards_play_fund, network_rewards_security_fund") {
			t.Fatalf("the refusal does not say what is set and what is missing: %v", err)
		}
	}

	// NetworkRewardsSet: the environment over the file, trimmed; an empty
	// value leaves the key; an unreadable height is an error; nil cfg and nil
	// getenv are fine.
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	cfg := &Config{NetworkRewardsActivationHeight: 5, NetworkRewardsOpsFund: other.OpsFund,
		NetworkRewardsPlayFund: other.PlayFund, NetworkRewardsSecurityFund: other.SecurityFund}
	if set, err := NetworkRewardsSet(cfg, getenv); err != nil || set != (NetworkRewardsValues{5, other.OpsFund, other.PlayFund, other.SecurityFund}) {
		t.Fatalf("file only: %+v %v", set, err)
	}
	env["QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT"] = " 6 "
	env["QSDM_NETWORK_REWARDS_PLAY_FUND"] = "  "
	env["QSDM_NETWORK_REWARDS_SECURITY_FUND"] = " " + pub.SecurityFund + "\t"
	if set, err := NetworkRewardsSet(cfg, getenv); err != nil || set != (NetworkRewardsValues{6, other.OpsFund, other.PlayFund, pub.SecurityFund}) {
		t.Fatalf("environment over the file: %+v %v", set, err)
	}
	env["QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT"] = "1,210,000"
	if _, err := NetworkRewardsSet(cfg, getenv); err == nil || !strings.Contains(err.Error(), "not a block height") {
		t.Fatalf("an unreadable height: %v", err)
	}
	if _, _, err := NetworkRewardsFor(nil, getenv); err == nil {
		t.Fatal("NetworkRewardsFor accepted an unreadable height")
	}
	if set, err := NetworkRewardsSet(nil, nil); err != nil || set != (NetworkRewardsValues{}) {
		t.Fatalf("nil config and environment: %+v %v", set, err)
	}
}
