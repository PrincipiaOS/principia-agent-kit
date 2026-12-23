package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
)

// TestMain makes the package hermetic by default: config, data, and token
// all start scoped to a package temp dir (or empty), so a test that skips
// newHarness cannot read — let alone save over — the user's real
// ~/.config/principia state, and cannot inherit a developer's live
// PRINCIPIA_EVALUATOR_TOKEN from the shell. newHarness's per-test t.Setenv
// calls still override this. See internal/receipts/hermetic_test.go for the
// incident that motivated the pattern.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "principia-cli-tests")
	if err != nil {
		fmt.Fprintf(os.Stderr, "cli tests: hermetic temp dir: %v\n", err)
		os.Exit(1)
	}
	os.Setenv(config.EnvConfigPath, filepath.Join(dir, "config.toml"))
	os.Setenv(config.EnvDataHome, dir)
	os.Setenv(config.EnvEvaluatorToken, "")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
