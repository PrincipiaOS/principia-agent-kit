package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestMain makes the package hermetic by default: config and data paths
// point at a package-wide temp dir, so a test that forgets hermetic(t)
// cannot read — let alone save over — the user's real
// ~/.config/principia/config.toml. This is the package that owns Save(),
// and rotation-test fixtures clobbered that file twice before the guard
// existed (2026-12-18 and 2026-12-22); the guard blocks chain-id swaps,
// this blocks writes to the remaining fields. Per-test t.Setenv in
// hermetic(t) still overrides this. See
// internal/receipts/hermetic_test.go for the full incident note.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "principia-config-tests")
	if err != nil {
		fmt.Fprintf(os.Stderr, "config tests: hermetic temp dir: %v\n", err)
		os.Exit(1)
	}
	os.Setenv(EnvConfigPath, filepath.Join(dir, "config.toml"))
	os.Setenv(EnvDataHome, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
