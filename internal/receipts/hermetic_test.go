package receipts

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
)

// TestMain makes the package hermetic by default: config and data paths
// point at a package-wide temp dir, so a test that persists state through
// cfg.Save() without calling hermeticEnv lands there instead of in the
// user's real ~/.config/principia/config.toml — the file that carries the
// machine's receipt-chain id (ledger R7). That clobber happened twice
// (2026-12-18 and 2026-12-22, both TestBufferRotationDropsSyncedPrefix
// saving a rotation fixture over the real chain id). Per-test t.Setenv in
// hermeticEnv still overrides this.
//
// Helper processes (TestBufferSurvivesKillMidWrite) skip the setup: their
// parent passes scoped paths via cmd.Env, and a SIGKILL'd helper never
// reaches the RemoveAll below, so a full setup here would leak one temp
// dir per killed round.
func TestMain(m *testing.M) {
	if os.Getenv("GO_HELPER_WRITER") == "1" {
		os.Exit(m.Run())
	}
	dir, err := os.MkdirTemp("", "principia-receipts-tests")
	if err != nil {
		fmt.Fprintf(os.Stderr, "receipts tests: hermetic temp dir: %v\n", err)
		os.Exit(1)
	}
	os.Setenv(config.EnvConfigPath, filepath.Join(dir, "config.toml"))
	os.Setenv(config.EnvDataHome, dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
