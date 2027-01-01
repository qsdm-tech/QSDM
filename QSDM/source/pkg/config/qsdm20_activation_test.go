package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The qsdm20 release carries its QSDM-20 height like rc1120 carries its rules
// height: unset or 0 is 1,400,000, a non-zero key or env value overrides it,
// an env 0 cannot switch it off, and a malformed env value stops the boot.
func TestQSDM20ActivationHeight_DefaultTOMLYAMLAndEnv(t *testing.T) {
	if QSDM20DefaultActivationHeight != 1_400_000 {
		t.Fatalf("release default = %d, want 1400000", QSDM20DefaultActivationHeight)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "qsdm.toml")
	if err := os.WriteFile(path, []byte("[consensus]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("CONFIG_FILE", path)
	t.Setenv("QSDM_QSDM20_ACTIVATION_HEIGHT", "")
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.QSDM20ActivationHeight != 1_400_000 {
		t.Fatalf("unset key: got %d, want the release default 1400000", cfg.QSDM20ActivationHeight)
	}

	if err := os.WriteFile(path, []byte("[consensus]\nqsdm20_activation_height = 0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if cfg, err = LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 1_400_000 {
		t.Fatalf("explicit 0 must keep the release default: %d %v", cfg.QSDM20ActivationHeight, err)
	}
	if cfg, err = LoadConfigFile(path); err != nil || cfg.QSDM20ActivationHeight != 1_400_000 {
		t.Fatalf("LoadConfigFile: %d %v", cfg.QSDM20ActivationHeight, err)
	}

	if err := os.WriteFile(path, []byte("[consensus]\nqsdm20_activation_height = 910000\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if cfg, err = LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 910_000 {
		t.Fatalf("toml key not read: %d %v", cfg.QSDM20ActivationHeight, err)
	}

	yamlPath := filepath.Join(dir, "qsdm.yaml")
	if err := os.WriteFile(yamlPath, []byte("consensus:\n  qsdm20_activation_height: 910001\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("CONFIG_FILE", yamlPath)
	if cfg, err = LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 910_001 {
		t.Fatalf("yaml key not read: %d %v", cfg.QSDM20ActivationHeight, err)
	}

	t.Setenv("QSDM_QSDM20_ACTIVATION_HEIGHT", "910002")
	if cfg, err = LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 910_002 {
		t.Fatalf("env override not applied: %d %v", cfg.QSDM20ActivationHeight, err)
	}

	t.Setenv("QSDM_QSDM20_ACTIVATION_HEIGHT", "0")
	if cfg, err = LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 910_001 {
		t.Fatalf("env 0 must not override: %d %v", cfg.QSDM20ActivationHeight, err)
	}
	t.Setenv("CONFIG_FILE", path)
	if err := os.WriteFile(path, []byte("[consensus]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if cfg, err = LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 1_400_000 {
		t.Fatalf("env 0 with no key must keep the release default: %d %v", cfg.QSDM20ActivationHeight, err)
	}
}

func TestQSDM20ActivationHeight_MalformedEnvStopsBoot(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "qsdm.toml")
	if err := os.WriteFile(path, []byte("[consensus]\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	t.Setenv("CONFIG_FILE", path)
	for _, v := range []string{"1,400,000", "1_400_000", "-1", "1400000x", "1.4e6", "18446744073709551616"} {
		t.Setenv("QSDM_QSDM20_ACTIVATION_HEIGHT", v)
		_, err := LoadConfig()
		if err == nil || !strings.Contains(err.Error(), "QSDM_QSDM20_ACTIVATION_HEIGHT") {
			t.Fatalf("env %q: want a boot error naming QSDM_QSDM20_ACTIVATION_HEIGHT, got %v", v, err)
		}
	}
	t.Setenv("QSDM_QSDM20_ACTIVATION_HEIGHT", " 1400000 ")
	if cfg, err := LoadConfig(); err != nil || cfg.QSDM20ActivationHeight != 1_400_000 {
		t.Fatalf("a well-formed value must load: %v", err)
	}
}
