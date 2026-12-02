package main

// network_rewards_wiring.go: the node-process surface of the network-funded
// rewards rules (the rules live in pkg/chain/network_rewards.go): the config
// mapping, the boot line and the qsdm_network_rewards_* metrics.

import (
	"os"

	"github.com/blackbeardONE/QSDM/internal/logging"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
	"github.com/blackbeardONE/QSDM/pkg/monitoring"
)

// networkRewardsConfig is the network-rewards setting the node runs with
// (config.NetworkRewardsFor): the [consensus] network_rewards_* keys with
// QSDM_NETWORK_REWARDS_* over them; none set is the values published with
// this release, built into the binary like the PULSE height, so an upgrade
// that keeps an old config agrees with the network. A partial setting or a
// height that is not a number is an error, and main and the replay refuse
// the boot with exit 78, as for a bad fund address.
func networkRewardsConfig(cfg *config.Config) (chain.NetworkRewardsConfig, error) {
	v, _, err := config.NetworkRewardsFor(cfg, os.Getenv)
	if err != nil {
		return chain.NetworkRewardsConfig{}, err
	}
	return chainNetworkRewards(v), nil
}

func chainNetworkRewards(v config.NetworkRewardsValues) chain.NetworkRewardsConfig {
	return chain.NetworkRewardsConfig{ActivationHeight: v.ActivationHeight, OpsFund: v.OpsFund,
		PlayFund: v.PlayFund, SecurityFund: v.SecurityFund}
}

// logNetworkRewards is the boot line: the four rules and the values every
// validator must share, or that the rules are off. The published values give
// the same line (and fingerprint) whether they come from the binary or are
// set explicitly; other values add a warning with both fingerprints.
func logNetworkRewards(logger *logging.Logger) {
	nr, on := chain.NetworkRewards()
	if !on {
		logger.Info("Network rewards are not scheduled (no activation height)",
			"config", "[consensus] network_rewards_activation_height",
			"env", "QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT")
		return
	}
	published := chainNetworkRewards(config.PublishedNetworkRewards())
	logger.Info("Network rewards scheduled",
		"from_height", nr.ActivationHeight,
		"block_reward_dust", chain.NetworkRewardsBlockRewardDust,
		"halving", "when the epoch allocation is used up (cap 90,000,000 CELL unchanged)",
		"split_bps_miner_ops_play_security", "8500/800/500/200",
		"ops_fund", nr.OpsFund,
		"play_fund", nr.PlayFund,
		"security_fund", nr.SecurityFund,
		"security_ceiling_dust", chain.SecurityFundCeilingDust,
		"owner_epoch_cap_counts", "the miner's 85% share",
		"fingerprint", chain.NetworkRewardsFingerprint(),
		"published_values", nr == published,
		"warning", "every validator must use these exact values")
	if nr != published {
		logger.Warn("Network rewards differ from the values published with this release: from its height this node follows other rules than the network and leaves it",
			"fingerprint", chain.NetworkRewardsFingerprint(),
			"published_fingerprint", chain.NetworkRewardsFingerprintOf(published),
			"published_from_height", published.ActivationHeight,
			"published_ops_fund", published.OpsFund,
			"published_play_fund", published.PlayFund,
			"published_security_fund", published.SecurityFund,
			"config", "[consensus] network_rewards_* (leave all four unset for the published values)",
			"env", "QSDM_NETWORK_REWARDS_*")
	}
}

// networkRewardsMetricsCollector exports the activation, the reward of the
// next block, and the three funds' balances.
func networkRewardsMetricsCollector(accounts *chain.AccountStore, producer *chain.BlockProducer) monitoring.MetricCollector {
	schedule := chain.DefaultEmissionSchedule()
	balance := func(addr string) float64 {
		if accounts == nil || addr == "" {
			return 0
		}
		if acc, ok := accounts.Get(addr); ok && acc != nil {
			return acc.Balance
		}
		return 0
	}
	return func() []monitoring.Metric {
		nr, _ := chain.NetworkRewards()
		var next uint64
		if producer != nil && producer.HasTip() {
			next = producer.TipHeight() + 1
		}
		security := balance(nr.SecurityFund)
		atCeiling := 0.0
		if nr.ActivationHeight > 0 && security*float64(chain.DustPerCell) >= float64(chain.SecurityFundCeilingDust) {
			atCeiling = 1
		}
		return []monitoring.Metric{
			{Name: "qsdm_network_rewards_activation_height", Type: monitoring.MetricGauge,
				Help:  "First height of the network-funded rewards rules (0 = not scheduled)",
				Value: float64(nr.ActivationHeight)},
			{Name: "qsdm_network_rewards_block_reward_dust", Type: monitoring.MetricGauge,
				Help:  "Scheduled reward of the next block in dust, with the network-rewards rule",
				Value: float64(schedule.RewardDustAt(next))},
			{Name: "qsdm_network_rewards_ops_fund_balance_cell", Type: monitoring.MetricGauge,
				Help:  "Operations fund balance in CELL",
				Value: balance(nr.OpsFund)},
			{Name: "qsdm_network_rewards_play_fund_balance_cell", Type: monitoring.MetricGauge,
				Help:  "Play Rewards fund balance in CELL",
				Value: balance(nr.PlayFund)},
			{Name: "qsdm_network_rewards_security_fund_balance_cell", Type: monitoring.MetricGauge,
				Help:  "Security fund balance in CELL",
				Value: security},
			{Name: "qsdm_network_rewards_security_fund_at_ceiling", Type: monitoring.MetricGauge,
				Help:  "1 while the Security fund holds 100,000 CELL or more (its share goes to the miner)",
				Value: atCeiling},
		}
	}
}
