package config

// The rc1120 rules height (chain.SetRC1120RulesHeight) comes from [consensus] rc1120_rules_activation_height or
// QSDM_RC1120_RULES_ACTIVATION_HEIGHT; unset (or 0) is the compiled release default, block 1,320,000.

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRC1120RulesActivationHeight_ConfigKey(t *testing.T) {
	rc1113WriteConfig(t, "[consensus]\nrc1120_rules_activation_height = 1300000\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1300000 {
		t.Fatalf("config key not read: got %d", cfg.RC1120RulesActivationHeight)
	}
}

func TestRC1120RulesActivationHeight_DefaultAndEnv(t *testing.T) {
	if RC1120RulesDefaultActivationHeight != 1320000 {
		t.Fatalf("release default is %d, want 1320000", RC1120RulesDefaultActivationHeight)
	}
	rc1113WriteConfig(t, "[consensus]\n")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1320000 {
		t.Fatalf("unset key: got %d, want the release default 1320000", cfg.RC1120RulesActivationHeight)
	}
	rc1113WriteConfig(t, "[consensus]\nrc1120_rules_activation_height = 0\n")
	if cfg, err = LoadConfig(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1320000 {
		t.Fatalf("explicit 0: got %d, want the release default 1320000 (a node cannot switch the rules off)", cfg.RC1120RulesActivationHeight)
	}
	// "0" in the environment is not an override either: it cannot switch the release default off on one node.
	t.Setenv("QSDM_RC1120_RULES_ACTIVATION_HEIGHT", "0")
	if cfg, err = LoadConfig(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1320000 {
		t.Fatalf("env 0, no key: got %d, want the release default 1320000", cfg.RC1120RulesActivationHeight)
	}
	t.Setenv("QSDM_RC1120_RULES_ACTIVATION_HEIGHT", "1310000")
	if cfg, err = LoadConfig(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1310000 {
		t.Fatalf("env not applied: got %d", cfg.RC1120RulesActivationHeight)
	}
	rc1113WriteConfig(t, "[consensus]\nrc1120_rules_activation_height = 1300000\n")
	t.Setenv("QSDM_RC1120_RULES_ACTIVATION_HEIGHT", "0")
	if cfg, err = LoadConfig(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1300000 {
		t.Fatalf("env 0: got %d, want the configured 1300000", cfg.RC1120RulesActivationHeight)
	}
}

func TestRC1120RulesActivationHeight_LoadConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qsdm.toml")
	if err := os.WriteFile(path, []byte("[consensus]\nrc1120_rules_activation_height = 1300000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1300000 {
		t.Fatalf("LoadConfigFile: got %d, want 1300000", cfg.RC1120RulesActivationHeight)
	}
}

func TestRC1120RulesActivationHeight_LoadConfigFileDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qsdm.toml")
	if err := os.WriteFile(path, []byte("[consensus]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFile(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.RC1120RulesActivationHeight != 1320000 {
		t.Fatalf("LoadConfigFile: got %d, want the release default 1320000", cfg.RC1120RulesActivationHeight)
	}
}
