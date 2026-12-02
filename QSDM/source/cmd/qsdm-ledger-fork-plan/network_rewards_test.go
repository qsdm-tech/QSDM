package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
	"github.com/blackbeardONE/QSDM/pkg/mempool"
)

// rc1119: from the network-rewards height the schedule pays 4.56 CELL, so a
// 4.56 reward there follows the schedule once the planner has the core's
// setting (-core-config), and is a violation without it, as before.
func TestAnalyzeNetworkRewardsSchedule(t *testing.T) {
	dir := t.TempDir()
	paths := writeFixture(t, dir, false, false)
	genesis := fixtureBlock(0, "", &mempool.Tx{ID: "genesis", Sender: chain.MiningRewardFunderAddress,
		Recipient: chain.MiningRewardFunderAddress, Amount: 1, Nonce: 0})
	reward := &mempool.Tx{ID: "solo-reward-1-miner", Sender: chain.MiningRewardFunderAddress, Recipient: "miner",
		Amount: 4.56, Nonce: 1, ContractID: chain.MiningRewardContractID}
	writeNDJSON(t, paths.chain, genesis, fixtureBlock(1, genesis.Hash, reward))
	opts := analyzeOptions{AccountsPath: paths.accounts, ChainPath: paths.chain, EnrollmentPath: paths.enrollment,
		StakingPath: paths.staking, MinNoticeBlocks: 10, Now: time.Unix(1_700_000_000, 0)}

	without, err := analyze(opts)
	if err != nil {
		t.Fatal(err)
	}
	assertCheck(t, without, "mining-rewards-follow-schedule", false)

	if err := chain.SetNetworkRewards(chain.NetworkRewardsConfig{ActivationHeight: 1, OpsFund: strings.Repeat("a1", 32),
		PlayFund: strings.Repeat("b2", 32), SecurityFund: strings.Repeat("c3", 32)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{}) })
	with, err := analyze(opts)
	if err != nil {
		t.Fatal(err)
	}
	assertCheck(t, with, "mining-rewards-follow-schedule", true)
}

// The setting is resolved as the core resolves it (config.NetworkRewardsFor):
// [consensus] keys of the config file, QSDM_NETWORK_REWARDS_* over them; none
// set is the values published with this release; a partial setting, a height
// that is not a number and a missing file are errors.
func TestNetworkRewardsSettingFromCoreConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ops, play, sec := strings.Repeat("a1", 32), strings.Repeat("b2", 32), strings.Repeat("c3", 32)
	cfg := write("core.toml", "[consensus]\nnetwork_rewards_activation_height = 1210000\nnetwork_rewards_ops_fund = \""+ops+
		"\"\nnetwork_rewards_play_fund = \""+play+"\"\nnetwork_rewards_security_fund = \""+sec+"\"\n")
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	nr, published, err := networkRewardsSetting(cfg, getenv)
	if err != nil || published || nr != (chain.NetworkRewardsConfig{ActivationHeight: 1210000, OpsFund: ops, PlayFund: play, SecurityFund: sec}) {
		t.Fatalf("file: %+v published=%v %v", nr, published, err)
	}
	env["QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT"] = " 1300000 "
	if nr, _, err = networkRewardsSetting(cfg, getenv); err != nil || nr.ActivationHeight != 1300000 {
		t.Fatalf("env over file: %+v %v", nr, err)
	}
	env["QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT"] = "12x"
	if _, _, err = networkRewardsSetting(cfg, getenv); err == nil {
		t.Fatal("a height that is not a number was accepted")
	}
	delete(env, "QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT")
	if _, _, err = networkRewardsSetting(filepath.Join(dir, "absent.toml"), getenv); err == nil {
		t.Fatal("a missing config file was accepted")
	}
	if _, _, err = networkRewardsSetting(write("partial.toml", "[consensus]\nnetwork_rewards_activation_height = 1210000\n"), getenv); !errors.Is(err, config.ErrNetworkRewardsPartial) {
		t.Fatalf("a height without the funds: %v", err)
	}
	pub := config.PublishedNetworkRewards()
	want := chain.NetworkRewardsConfig{ActivationHeight: pub.ActivationHeight, OpsFund: pub.OpsFund, PlayFund: pub.PlayFund, SecurityFund: pub.SecurityFund}
	if nr, published, err = networkRewardsSetting("", getenv); err != nil || !published || nr != want {
		t.Fatalf("no file, no env: %+v published=%v %v, want the published values", nr, published, err)
	}
}
