package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
	"github.com/blackbeardONE/QSDM/pkg/envcompat"
	"github.com/blackbeardONE/QSDM/pkg/mining"
	"github.com/blackbeardONE/QSDM/pkg/mining/enrollment"
	"github.com/blackbeardONE/QSDM/pkg/producerpolicy"
)

// The consensus settings a follower reads blocks with. Block hashes (the tx
// content root height), signature checks (signed blocks), the issuance
// schedule (network rewards) and the task replay (edge relay-only, rc1113 ...)
// depend on them, so every subcommand loads the node's own configuration file
// and applies it exactly as cmd/qsdm main() does before its restore block.
// TestApplyConsensusMatchesQSDM pins applyConsensus against cmd/qsdm's
// hl1ReplayConsensusSettings (which cmd/qsdm's own tests pin against main()).

// scanConsensus is what a subcommand needs from the configuration.
type scanConsensus struct {
	cfg        *config.Config
	transition *producerpolicy.Transition
	epochs     []producerpolicy.Epoch
}

// loadConsensus loads path (a node's core.toml) without environment overrides
// and applies its consensus settings. A producer transition is required: the
// history check verifies every block against its schedule.
func loadConsensus(path string) (*scanConsensus, error) {
	if path == "" {
		return nil, errors.New("-config is required (the node's core.toml with its [consensus] table and producer schedule)")
	}
	cfg, err := config.LoadConfigFile(path)
	if err != nil {
		return nil, err
	}
	if cfg.ProducerTransition == nil {
		return nil, fmt.Errorf("%s has no [consensus.producer_transition]: the scan verifies every block against the producer schedule", path)
	}
	if err := cfg.ProducerTransition.Validate(); err != nil {
		return nil, err
	}
	if err := applyConsensus(cfg); err != nil {
		return nil, err
	}
	return &scanConsensus{cfg: cfg, transition: cfg.ProducerTransition, epochs: cfg.ProducerTransition.Schedule()}, nil
}

// applyConsensus applies the package-level consensus settings that cmd/qsdm
// main() applies before its restore block, from the same config, in the same
// order (cmd/qsdm hl1ReplayConsensusSettings). It returns an error where that
// function exits.
func applyConsensus(cfg *config.Config) error {
	if envcompat.Truthy("QSDM_V2_ACTIVE", "QSDM_V2_ACTIVE") {
		mining.SetForkV2Height(0)
	}
	if cfg.MiningOperatorPublicKeyRetentionHeight > 0 {
		enrollment.SetOperatorPublicKeyRetentionHeight(cfg.MiningOperatorPublicKeyRetentionHeight)
	}
	chain.SetSignedCertificateActivationHeight(cfg.SignedConsensusActivationHeight)
	chain.SetSignedBlockActivationHeight(cfg.SignedConsensusActivationHeight)
	chain.SetEvidenceProofActivationHeight(cfg.SignedConsensusActivationHeight)
	chain.SetTaskActionSignatureActivationHeight(cfg.TaskActionSignatureActivationHeight)
	chain.SetTxContentRootActivationHeight(cfg.TxContentRootActivationHeight)
	chain.SetEnrollmentStateRootActivationHeight(cfg.EnrollmentStateRootActivationHeight)
	chain.SetRC1113RulesHeight(cfg.RC1113RulesActivationHeight)
	chain.SetRC1120RulesHeight(cfg.RC1120RulesActivationHeight)
	if err := applyPulseParams(cfg); err != nil {
		return fmt.Errorf("invalid [consensus] pulse_* settings: %w", err)
	}
	chain.SetPoEActivationHeight(cfg.PoEActivationHeight)
	chain.SetEdgeRelayOnlyActivationHeight(cfg.EdgeRelayOnlyActivationHeight)
	nrCfg, nrErr := networkRewardsConfig(cfg)
	if nrErr == nil {
		nrErr = chain.SetNetworkRewards(nrCfg)
	}
	if nrErr != nil {
		return fmt.Errorf("network rewards: %v ([consensus] network_rewards_*, QSDM_NETWORK_REWARDS_*)", nrErr)
	}
	chain.SetStreamEd25519RetirementHeight(cfg.StreamEd25519RetirementHeight)
	chain.SetQSDM20ActivationHeight(cfg.QSDM20ActivationHeight)
	chain.SetRequireSignedCertificates(cfg.RequireSignedVotes)
	chain.SetRequireSignedBlocks(cfg.RequireSignedVotes)
	chain.SetRequireEvidenceProof(cfg.RequireSignedVotes)
	return nil
}

// applyPulseParams is cmd/qsdm's (pulse_wiring.go).
func applyPulseParams(cfg *config.Config) error {
	p, err := chain.ParsePulseConfig(cfg.PulseActivationHeight, cfg.PulseMaxFeeBPS, cfg.PulsePools,
		cfg.PulsePayeeEpochCapCell, cfg.PulseReclaimAfterBlocks)
	if err != nil {
		return err
	}
	return chain.SetPulseParams(p)
}

// networkRewardsConfig is cmd/qsdm's (network_rewards_wiring.go).
func networkRewardsConfig(cfg *config.Config) (chain.NetworkRewardsConfig, error) {
	v, _, err := config.NetworkRewardsFor(cfg, os.Getenv)
	if err != nil {
		return chain.NetworkRewardsConfig{}, err
	}
	return chainNetworkRewards(v), nil
}

// chainNetworkRewards is cmd/qsdm's (network_rewards_wiring.go).
func chainNetworkRewards(v config.NetworkRewardsValues) chain.NetworkRewardsConfig {
	return chain.NetworkRewardsConfig{ActivationHeight: v.ActivationHeight, OpsFund: v.OpsFund,
		PlayFund: v.PlayFund, SecurityFund: v.SecurityFund}
}

// settingsLines describes the settings in force, for the report.
func settingsLines(c *scanConsensus) []string {
	nr, on := chain.NetworkRewards()
	nrLine := "network rewards           off"
	if on {
		nrLine = fmt.Sprintf("network rewards           from %d, fingerprint %s", nr.ActivationHeight, chain.NetworkRewardsFingerprint())
	}
	lines := []string{
		fmt.Sprintf("config                    %s", c.cfg.ConfigFileUsed),
		fmt.Sprintf("tx content root from      %d", chain.TxContentRootActivationHeight()),
		fmt.Sprintf("signed blocks required    %v from %d", chain.RequireSignedBlocks(), chain.SignedBlockActivationHeight()),
		fmt.Sprintf("task action sigs from     %d", chain.TaskActionSignatureActivationHeight()),
		fmt.Sprintf("edge relay-only from      %d", chain.EdgeRelayOnlyActivationHeight()),
		fmt.Sprintf("rc1113 rules from         %d", chain.RC1113RulesHeight()),
		fmt.Sprintf("rc1120 rules height       %d (the scan evaluates the rc1120 rules as if active)", chain.RC1120RulesHeight()),
		nrLine,
		fmt.Sprintf("producer schedule         version %d, %d epochs", c.transition.Version, len(c.epochs)),
	}
	for _, e := range c.epochs {
		cp := ""
		if e.CheckpointHash != "" {
			cp = " after block " + fmt.Sprint(e.FromHeight-1) + " " + e.CheckpointHash
		}
		lines = append(lines, fmt.Sprintf("  from %d %s%s", e.FromHeight, e.ProducerID, cp))
	}
	return lines
}
