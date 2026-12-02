package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The network-funded rewards values of the rc1119 release (owner, 2026-11-20):
// the rules start at block 1,210,000, the PULSE height (about 26 November
// 2026), with the three fund addresses the network published. Like the PULSE
// height they are built into the binary: a node whose config and environment
// set none of the four runs with them, so an upgrade that keeps an old
// core.toml (the installer writes the config only on a fresh install) agrees
// with the network with no settings change. See ResolveNetworkRewards.
const (
	NetworkRewardsDefaultActivationHeight uint64 = 1_210_000
	NetworkRewardsDefaultOpsFund                 = "13d786706accfbe77c5ddf6fc6757e1cca07bd01aff0cad3dcf9411d92cf11c9"
	NetworkRewardsDefaultPlayFund                = "b8fcf6a1f352aacd5b6abf03b77c499ca9b110905809a86f631c6c72eb525dff"
	NetworkRewardsDefaultSecurityFund            = "4146b9a5cdb287c46c1ce67f6e377af7d5bc0c5f83cbef7403f0346b5433e301"
)

// NetworkRewardsValues are the four network-rewards values: the activation
// height (0: not set) and the Operations, Play Rewards and Security fund
// addresses ("": not set).
type NetworkRewardsValues struct {
	ActivationHeight uint64
	OpsFund          string
	PlayFund         string
	SecurityFund     string
}

// PublishedNetworkRewards are the values built into this release
// (NetworkRewardsDefault*).
func PublishedNetworkRewards() NetworkRewardsValues {
	return NetworkRewardsValues{ActivationHeight: NetworkRewardsDefaultActivationHeight, OpsFund: NetworkRewardsDefaultOpsFund,
		PlayFund: NetworkRewardsDefaultPlayFund, SecurityFund: NetworkRewardsDefaultSecurityFund}
}

// ErrNetworkRewardsPartial refuses a setting that names some of the four
// values but not all: a forgotten key would otherwise fall back silently to a
// published value and mix two settings.
var ErrNetworkRewardsPartial = errors.New("only some of the four network-rewards values are set: set all four " +
	"([consensus] network_rewards_activation_height, network_rewards_ops_fund, network_rewards_play_fund, " +
	"network_rewards_security_fund, or QSDM_NETWORK_REWARDS_*), or none for the values published with this release")

// NetworkRewardsSet is what the operator set for the network rewards: cfg's
// [consensus] network_rewards_* keys with the QSDM_NETWORK_REWARDS_* values
// getenv returns over them, as LoadConfig applies the environment (trimmed; an
// empty value leaves the key as it is). Unlike LoadConfig, which ignores it, an
// activation height that is not a number is an error: the setting is consensus
// and must never be read differently from what was written. cfg may be nil (no
// config file).
func NetworkRewardsSet(cfg *Config, getenv func(string) string) (NetworkRewardsValues, error) {
	var set NetworkRewardsValues
	if cfg != nil {
		set = NetworkRewardsValues{ActivationHeight: cfg.NetworkRewardsActivationHeight, OpsFund: cfg.NetworkRewardsOpsFund,
			PlayFund: cfg.NetworkRewardsPlayFund, SecurityFund: cfg.NetworkRewardsSecurityFund}
	}
	if getenv == nil {
		return set, nil
	}
	if v := strings.TrimSpace(getenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT")); v != "" {
		h, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return set, fmt.Errorf("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT %q is not a block height: %v", v, err)
		}
		set.ActivationHeight = h
	}
	for _, f := range []struct {
		env string
		dst *string
	}{{"QSDM_NETWORK_REWARDS_OPS_FUND", &set.OpsFund}, {"QSDM_NETWORK_REWARDS_PLAY_FUND", &set.PlayFund},
		{"QSDM_NETWORK_REWARDS_SECURITY_FUND", &set.SecurityFund}} {
		if v := strings.TrimSpace(getenv(f.env)); v != "" {
			*f.dst = v
		}
	}
	return set, nil
}

// ResolveNetworkRewards is the network-rewards setting a node runs with, from
// what its operator set:
//   - none of the four: the published values (PublishedNetworkRewards);
//   - all four: those values. published reports whether they are the
//     published ones; with others the node follows other rules from its
//     height, its fingerprint differs from the network's, and it leaves the
//     network there (the boot line warns);
//   - some but not all: ErrNetworkRewardsPartial, and the node must not start.
//
// Below the activation height nothing changes either way.
func ResolveNetworkRewards(set NetworkRewardsValues) (v NetworkRewardsValues, published bool, err error) {
	var named, missing []string
	for _, f := range []struct {
		key string
		ok  bool
	}{{"network_rewards_activation_height", set.ActivationHeight != 0}, {"network_rewards_ops_fund", set.OpsFund != ""},
		{"network_rewards_play_fund", set.PlayFund != ""}, {"network_rewards_security_fund", set.SecurityFund != ""}} {
		if f.ok {
			named = append(named, f.key)
		} else {
			missing = append(missing, f.key)
		}
	}
	switch len(named) {
	case 0:
		return PublishedNetworkRewards(), true, nil
	case 4:
		return set, set == PublishedNetworkRewards(), nil
	}
	return NetworkRewardsValues{}, false, fmt.Errorf("%w (set: %s; missing: %s)", ErrNetworkRewardsPartial,
		strings.Join(named, ", "), strings.Join(missing, ", "))
}

// NetworkRewardsFor is the network-rewards setting a node with cfg (nil: no
// config file) and that environment runs with: ResolveNetworkRewards of
// NetworkRewardsSet. The core, its replay and the offline tools (hl-audit,
// qsdm-ledger-fork-plan) all take it from here, so they agree.
func NetworkRewardsFor(cfg *Config, getenv func(string) string) (NetworkRewardsValues, bool, error) {
	set, err := NetworkRewardsSet(cfg, getenv)
	if err != nil {
		return NetworkRewardsValues{}, false, err
	}
	return ResolveNetworkRewards(set)
}
