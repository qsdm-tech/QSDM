package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The example configs carry the public network's heights: with 0 a node set up
// from them would skip rules the live network enforces.
func TestExampleConfigsCarryTheLiveHeights(t *testing.T) {
	for _, name := range []string{"qsdm.yaml", "config/qsdm.toml.example"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "..", name))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), strings.TrimSuffix(filepath.Base(name), ".example"))
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CONFIG_FILE", path)
			cfg, err := LoadConfig()
			if err != nil {
				t.Fatalf("load: %v", err)
			}
			if cfg.PoEActivationHeight != 816_600 || cfg.EdgeRelayOnlyActivationHeight != 833_800 {
				t.Fatalf("poe %d, edge relay only %d; want 816600 and 833800", cfg.PoEActivationHeight, cfg.EdgeRelayOnlyActivationHeight)
			}
		})
	}
}
