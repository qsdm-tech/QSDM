package main

// rc1119: the network-funded rewards in the audit. From the activation height
// the schedule pays 4.56 CELL (legacymining.DefaultRewardCell follows the
// process's chain.SetNetworkRewards) and the owner epoch cap counts the miner's
// 85 % (chain.OwnerCapCountedCell), as core does; main reads the setting from
// -core-config and QSDM_NETWORK_REWARDS_*.

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackbeardONE/QSDM/internal/legacymining"
	"github.com/blackbeardONE/QSDM/pkg/chain"
	"github.com/blackbeardONE/QSDM/pkg/config"
)

var (
	nrOpsA      = strings.Repeat("a1", 32)
	nrPlayA     = strings.Repeat("b2", 32)
	nrSecurityA = strings.Repeat("c3", 32)
)

// The tests never read the host's /etc/qsdm-tech/core.toml or core.env; the
// ones that test the defaults set them to files of their own.
func init() { defaultCoreConfig, defaultCoreEnv = "", "" }

func setAuditNetworkRewards(t *testing.T, height uint64) {
	t.Helper()
	if err := chain.SetNetworkRewards(chain.NetworkRewardsConfig{ActivationHeight: height,
		OpsFund: nrOpsA, PlayFund: nrPlayA, SecurityFund: nrSecurityA}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chain.SetNetworkRewards(chain.NetworkRewardsConfig{}) })
}

// publishedFingerprint is the fingerprint of the values published with this
// release (config.NetworkRewardsDefault*).
func publishedFingerprint() string {
	return chain.NetworkRewardsFingerprintOf(chainNetworkRewards(config.PublishedNetworkRewards()))
}

// publishedSummary is the summary's network-rewards line for the published
// values read from src.
func publishedSummary(src string) string {
	return "network rewards: from height 1210000, funds ops " + config.NetworkRewardsDefaultOpsFund + " play " +
		config.NetworkRewardsDefaultPlayFund + " security " + config.NetworkRewardsDefaultSecurityFund + ", fingerprint " +
		publishedFingerprint() + ", the values published with this release (" + src + ")"
}

func offAuditNetworkRewards(t *testing.T) {
	t.Helper()
	if err := chain.SetNetworkRewards(chain.NetworkRewardsConfig{}); err != nil {
		t.Fatal(err)
	}
}

// nrEpochFixture pays minerA one full reward at each height, all in owner
// epoch 0 (blocks 0..n), under a v2 config with the given cap and a budget
// that never binds.
func nrEpochFixture(t *testing.T, capCell uint64, heights []uint64, tip uint64) (*fixture, canaryCfg) {
	t.Helper()
	c := v2Cfg(t, func(cf *legacymining.Config) {
		cf.OwnerEpochCapCell = capCell
		cf.BudgetCell = 1_000_000
	})
	f := &fixture{t: t, dir: t.TempDir(), origin: 0, h0: 2}
	f.chain(tip, "nr")
	f.boot(c, 2)
	for _, hgt := range heights {
		f.settle(hgt, c, minerA)
	}
	f.cfg, f.cfgHash = c.data, c.hash
	f.writeV2()
	return f, c
}

func span(from, n uint64) []uint64 {
	out := make([]uint64, n)
	for i := range out {
		out[i] = from + uint64(i)
	}
	return out
}

// From the activation height a 4.56 CELL block is within the schedule; without
// the setting the same block is above the old schedule, with a hint.
func TestNetworkRewardsAuditSchedule(t *testing.T) {
	requireHLSQLite(t)
	setAuditNetworkRewards(t, 5)
	f, c := nrEpochFixture(t, 100, []uint64{3, 4, 5, 6}, 8)
	if got := legacymining.DefaultRewardCell(6); math.Abs(got-4.56) > 1e-12 {
		t.Fatalf("reward at 6 = %v, want 4.56", got)
	}
	r := f.audit(func(o *Options) { o.CanaryConfig = c.data })
	wantPass(t, r)
	if r.NetworkRewards == nil || r.NetworkRewards.ActivationHeight != 5 || r.NetworkRewards.Fingerprint != chain.NetworkRewardsFingerprint() {
		t.Fatalf("report network_rewards %+v", r.NetworkRewards)
	}

	offAuditNetworkRewards(t)
	r = f.audit(func(o *Options) { o.CanaryConfig = c.data })
	wantFail(t, r, CodeRewardOverSchedule)
	if r.NetworkRewards != nil {
		t.Fatalf("network_rewards reported with the rule off: %+v", r.NetworkRewards)
	}
	for _, x := range r.Findings {
		if x.Code == CodeRewardOverSchedule {
			if x.Height == nil || *x.Height < 5 || !strings.Contains(x.Detail, "-core-config") {
				t.Fatalf("finding %+v", x)
			}
		}
	}
}

// The owner epoch cap counts the miner's 85 % from the activation height. With
// cap 4 an epoch allows 4 + 2*4.56 = 13.12 counted CELL: three 4.56 rewards
// (13.68 gross, 11.628 counted) pass, four (15.504 counted) fail. Counting the
// gross amount would fail the three.
func TestNetworkRewardsAuditOwnerCapCountsMinerShare(t *testing.T) {
	requireHLSQLite(t)
	setAuditNetworkRewards(t, 2)
	limit := 4 + 2*4.56*(1+legacymining.RewardSumSlack)
	if !(3*4.56 > limit && 3*0.85*4.56 <= limit && 4*0.85*4.56 > limit) {
		t.Fatalf("fixture arithmetic: limit %v", limit)
	}
	t.Run("three rewards pass", func(t *testing.T) {
		f, c := nrEpochFixture(t, 4, []uint64{3, 4, 5}, 8)
		r := f.audit(func(o *Options) { o.CanaryConfig = c.data })
		wantPass(t, r)
		a := ownerOf(t, r.Canary, minerA)
		if a.RewardTxs != 3 || math.Abs(a.Emitted-3*4.56) > 1e-9 || math.Abs(a.PeakEpochEmitted-3*0.85*4.56) > 1e-9 {
			t.Fatalf("owner A %+v", a)
		}
	})
	t.Run("four rewards fail", func(t *testing.T) {
		f, c := nrEpochFixture(t, 4, []uint64{3, 4, 5, 6}, 8)
		wantFail(t, f.audit(func(o *Options) { o.CanaryConfig = c.data }), CodeOwnerEpochCap)
	})
}

// The live numbers: owner_epoch_cap_cell 2000 allows 2000 + 2*4.56 counted CELL
// in an owner epoch, so 518 rewards of 4.56 (2,362.08 gross, about 2,000/0.85
// plus the two-reward slack) pass and 519 fail.
func TestNetworkRewardsAuditOwnerCapLiveNumbers(t *testing.T) {
	requireHLSQLite(t)
	setAuditNetworkRewards(t, 2)
	limit := 2000 + 2*4.56*(1+legacymining.RewardSumSlack)
	if !(518*0.85*4.56 <= limit && 519*0.85*4.56 > limit) {
		t.Fatalf("fixture arithmetic: limit %v", limit)
	}
	t.Run("518 pass", func(t *testing.T) {
		f, c := nrEpochFixture(t, 2000, span(3, 518), 530)
		wantPass(t, f.audit(func(o *Options) { o.CanaryConfig = c.data }))
	})
	t.Run("519 fail", func(t *testing.T) {
		f, c := nrEpochFixture(t, 2000, span(3, 519), 530)
		wantFail(t, f.audit(func(o *Options) { o.CanaryConfig = c.data }), CodeOwnerEpochCap)
	})
}

// Without the setting nothing changes: a 3.56 schedule and the gross cap.
func TestNetworkRewardsAuditOffUnchanged(t *testing.T) {
	requireHLSQLite(t)
	offAuditNetworkRewards(t)
	f, c := nrEpochFixture(t, 4, []uint64{3, 4, 5}, 8) // three 3.565 rewards = 10.69 <= 4 + 2*3.565
	r := f.audit(func(o *Options) { o.CanaryConfig = c.data })
	wantPass(t, r)
	a := ownerOf(t, r.Canary, minerA)
	if a.PeakEpochEmitted != a.Emitted || r.NetworkRewards != nil {
		t.Fatalf("owner A %+v, network_rewards %+v", a, r.NetworkRewards)
	}
	f, c = nrEpochFixture(t, 4, []uint64{3, 4, 5, 6}, 8) // four = 14.26 > 11.13
	wantFail(t, f.audit(func(o *Options) { o.CanaryConfig = c.data }), CodeOwnerEpochCap)
}

// main: -core-config and QSDM_NETWORK_REWARDS_* set the rule as for the core,
// the summary and the report carry the fingerprint, a bad setting exits 2, and
// the setting does not outlive the run.
func TestRunCLINetworkRewards(t *testing.T) {
	requireHLSQLite(t)
	for _, k := range []string{"QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "QSDM_NETWORK_REWARDS_OPS_FUND",
		"QSDM_NETWORK_REWARDS_PLAY_FUND", "QSDM_NETWORK_REWARDS_SECURITY_FUND"} {
		t.Setenv(k, "")
	}
	f := newFixture(t)
	f.write()
	dir := t.TempDir()
	good := filepath.Join(dir, "core.toml")
	toml := "[consensus]\nnetwork_rewards_activation_height = 1210000\nnetwork_rewards_ops_fund = \"" + nrOpsA +
		"\"\nnetwork_rewards_play_fund = \"" + nrPlayA + "\"\nnetwork_rewards_security_fund = \"" + nrSecurityA + "\"\n"
	if err := os.WriteFile(good, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	setAuditNetworkRewards(t, 1210000)
	wantFP := chain.NetworkRewardsFingerprint()
	offAuditNetworkRewards(t)

	var so, se bytes.Buffer
	if code := run([]string{"-state-dir", f.dir, "-core-config", good, "-temp-dir", t.TempDir()}, &so, &se); code != exitPass {
		t.Fatalf("exit %d\n%s%s", code, so.String(), se.String())
	}
	if !strings.Contains(so.String(), "network rewards: from height 1210000") || !strings.Contains(so.String(), "fingerprint "+wantFP) {
		t.Fatalf("summary %q", so.String())
	}
	if _, on := chain.NetworkRewards(); on {
		t.Fatal("the setting outlived the run")
	}
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-core-config", good, "-json", "-temp-dir", t.TempDir()}, &so, &se); code != exitPass {
		t.Fatalf("json: exit %d %s", code, se.String())
	}
	var rep Report
	if err := json.Unmarshal(so.Bytes(), &rep); err != nil || rep.NetworkRewards == nil || rep.NetworkRewards.Fingerprint != wantFP ||
		rep.NetworkRewards.SecurityFund != nrSecurityA {
		t.Fatalf("json report network_rewards %+v %v", rep.NetworkRewards, err)
	}
	if _, err := ParseReport(so.Bytes()); err != nil {
		t.Fatalf("the report with network_rewards is not a valid -prev: %v", err)
	}

	// The environment overrides the file, as for the core.
	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "1300000")
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-core-config", good, "-temp-dir", t.TempDir()}, &so, &se); code != exitPass ||
		!strings.Contains(so.String(), "network rewards: from height 1300000") {
		t.Fatalf("env override: exit %d %q %q", code, so.String(), se.String())
	}
	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "")

	if !strings.Contains(so.String(), "NOT the values published with this release") {
		t.Fatalf("other values than the published ones are not called out: %q", so.String())
	}

	// No setting: the values published with this release, built in as in the core.
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-temp-dir", t.TempDir()}, &so, &se); code != exitPass ||
		!strings.Contains(so.String(), publishedSummary("no core config")) {
		t.Fatalf("no setting: exit %d %q", code, so.String())
	}
	// The published values set explicitly: the same setting and fingerprint.
	pub := config.PublishedNetworkRewards()
	explicit := filepath.Join(dir, "published.toml")
	if err := os.WriteFile(explicit, []byte("[consensus]\nnetwork_rewards_activation_height = 1210000\nnetwork_rewards_ops_fund = \""+
		pub.OpsFund+"\"\nnetwork_rewards_play_fund = \""+pub.PlayFund+"\"\nnetwork_rewards_security_fund = \""+pub.SecurityFund+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-core-config", explicit, "-json", "-temp-dir", t.TempDir()}, &so, &se); code != exitPass {
		t.Fatalf("explicit published values: exit %d %s", code, se.String())
	}
	var pubRep Report
	if err := json.Unmarshal(so.Bytes(), &pubRep); err != nil || pubRep.NetworkRewards == nil || !pubRep.NetworkRewards.Published ||
		pubRep.NetworkRewards.Fingerprint != publishedFingerprint() || pubRep.NetworkRewards.PublishedFingerprint != "" {
		t.Fatalf("explicit published values: report %+v %v", pubRep.NetworkRewards, err)
	}

	// The producer host's default config is read without the flag; "none" reads no file.
	defaultCoreConfig = good
	t.Cleanup(func() { defaultCoreConfig = "" })
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-temp-dir", t.TempDir()}, &so, &se); code != exitPass ||
		!strings.Contains(so.String(), "network rewards: from height 1210000") || !strings.Contains(so.String(), "(core config "+good+")") {
		t.Fatalf("default config: exit %d %q %q", code, so.String(), se.String())
	}
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-core-config", "none", "-temp-dir", t.TempDir()}, &so, &se); code != exitPass ||
		!strings.Contains(so.String(), publishedSummary("no core config")) {
		t.Fatalf("-core-config none: exit %d %q", code, so.String())
	}
	defaultCoreConfig = filepath.Join(dir, "absent.toml")
	so.Reset()
	se.Reset()
	if code := run([]string{"-state-dir", f.dir, "-temp-dir", t.TempDir()}, &so, &se); code != exitPass ||
		!strings.Contains(so.String(), publishedSummary("no core config")) {
		t.Fatalf("absent default: exit %d %q", code, so.String())
	}
	defaultCoreConfig = ""

	// Refused settings: a height without the funds, an unreadable height, a missing file.
	noFunds := filepath.Join(dir, "nofunds.toml")
	if err := os.WriteFile(noFunds, []byte("[consensus]\nnetwork_rewards_activation_height = 1210000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, setup := range map[string]func() []string{
		"height without funds": func() []string { return []string{"-state-dir", f.dir, "-core-config", noFunds} },
		"unreadable height": func() []string {
			t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "12x")
			return []string{"-state-dir", f.dir, "-core-config", good}
		},
		"missing file": func() []string { return []string{"-state-dir", f.dir, "-core-config", filepath.Join(dir, "none.toml")} },
	} {
		so.Reset()
		se.Reset()
		args := setup()
		if code := run(args, &so, &se); code != exitUsage || !strings.Contains(se.String(), "network rewards") {
			t.Fatalf("%s: exit %d stderr %q", name, code, se.String())
		}
		t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "")
	}
}

// main: the QSDM_NETWORK_REWARDS_* lines of the core unit's EnvironmentFile
// are the core's environment (over -core-config, under this process's own
// environment); no other line of the file reaches the output; the producer's
// default file is read without the flag and "none" reads none; a bad height,
// a height without the funds or an unreadable file exits 2.
func TestRunCLINetworkRewardsCoreEnv(t *testing.T) {
	requireHLSQLite(t)
	for _, k := range []string{"QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "QSDM_NETWORK_REWARDS_OPS_FUND",
		"QSDM_NETWORK_REWARDS_PLAY_FUND", "QSDM_NETWORK_REWARDS_SECURITY_FUND"} {
		t.Setenv(k, "")
	}
	f := newFixture(t)
	f.write()
	dir := t.TempDir()
	writeFile := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const secret = "not-a-real-secret-but-must-stay-out"
	envFile := writeFile("core.env", "# the core's environment\r\nQSDM_JWT_HMAC_SECRET="+secret+"\r\n"+
		"QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT=1200000\r\n"+ // the later line wins, as in systemd
		"  QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT = \"1210000\" \r\n"+
		"QSDM_NETWORK_REWARDS_OPS_FUND='"+nrOpsA+"'\r\n"+
		"QSDM_NETWORK_REWARDS_PLAY_FUND="+nrPlayA+"\r\n"+
		"QSDM_NETWORK_REWARDS_SECURITY_FUND=\""+nrSecurityA+"\"\r\n"+
		"WEBVIEWER_PASSWORD="+secret+"\r\n")
	tomlFile := writeFile("core.toml", "[consensus]\nnetwork_rewards_activation_height = 1300000\nnetwork_rewards_ops_fund = \""+
		nrOpsA+"\"\nnetwork_rewards_play_fund = \""+nrPlayA+"\"\nnetwork_rewards_security_fund = \""+nrSecurityA+"\"\n")
	setAuditNetworkRewards(t, 1210000)
	wantFP := chain.NetworkRewardsFingerprint()
	offAuditNetworkRewards(t)

	var so, se bytes.Buffer
	runCase := func(args ...string) int {
		t.Helper()
		so.Reset()
		se.Reset()
		code := run(append([]string{"-state-dir", f.dir, "-temp-dir", t.TempDir()}, args...), &so, &se)
		if strings.Contains(so.String()+se.String(), secret) {
			t.Fatalf("%v: a line of the EnvironmentFile other than QSDM_NETWORK_REWARDS_* reached the output", args)
		}
		return code
	}

	// The EnvironmentFile alone.
	if code := runCase("-core-env", envFile, "-json"); code != exitPass {
		t.Fatalf("core env: exit %d %s", code, se.String())
	}
	var rep Report
	if err := json.Unmarshal(so.Bytes(), &rep); err != nil || rep.NetworkRewards == nil ||
		rep.NetworkRewards.ActivationHeight != 1210000 || rep.NetworkRewards.Fingerprint != wantFP ||
		rep.CoreEnv != envFile || rep.CoreConfig != "" {
		t.Fatalf("core env report: %+v core_env %q core_config %q %v", rep.NetworkRewards, rep.CoreEnv, rep.CoreConfig, err)
	}
	if _, on := chain.NetworkRewards(); on {
		t.Fatal("the setting outlived the run")
	}

	// Over -core-config, and this process's environment over both.
	if code := runCase("-core-config", tomlFile, "-core-env", envFile); code != exitPass ||
		!strings.Contains(so.String(), "network rewards: from height 1210000") ||
		!strings.Contains(so.String(), "(core config "+tomlFile+", core env "+envFile+")") {
		t.Fatalf("core env over core config: exit %d %q %q", code, so.String(), se.String())
	}
	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "1400000")
	if code := runCase("-core-config", tomlFile, "-core-env", envFile); code != exitPass ||
		!strings.Contains(so.String(), "network rewards: from height 1400000") {
		t.Fatalf("process env over core env: exit %d %q %q", code, so.String(), se.String())
	}
	t.Setenv("QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT", "")

	// The producer's default file without the flag; "none" reads none.
	defaultCoreEnv = envFile
	t.Cleanup(func() { defaultCoreEnv = "" })
	if code := runCase(); code != exitPass || !strings.Contains(so.String(), "network rewards: from height 1210000") ||
		!strings.Contains(so.String(), "(core env "+envFile+")") {
		t.Fatalf("default core env: exit %d %q %q", code, so.String(), se.String())
	}
	if code := runCase("-core-env", "none"); code != exitPass ||
		!strings.Contains(so.String(), publishedSummary("no core config")) {
		t.Fatalf("-core-env none: exit %d %q", code, so.String())
	}
	defaultCoreEnv = ""

	// Refused: a height the core would ignore (an inline comment is part of a
	// systemd value), a height without the funds, an unreadable file.
	funds := "QSDM_NETWORK_REWARDS_OPS_FUND=" + nrOpsA + "\nQSDM_NETWORK_REWARDS_PLAY_FUND=" + nrPlayA +
		"\nQSDM_NETWORK_REWARDS_SECURITY_FUND=" + nrSecurityA + "\n"
	for name, path := range map[string]string{
		"bad height":           writeFile("bad.env", "QSDM_JWT_HMAC_SECRET="+secret+"\nQSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT=1210000 # H\n"+funds),
		"height without funds": writeFile("nofunds.env", "QSDM_NETWORK_REWARDS_ACTIVATION_HEIGHT=1210000\n"),
		"missing file":         filepath.Join(dir, "absent.env"),
	} {
		if code := runCase("-core-env", path); code != exitUsage || !strings.Contains(se.String(), "network rewards") {
			t.Fatalf("%s: exit %d stderr %q", name, code, se.String())
		}
	}
}
