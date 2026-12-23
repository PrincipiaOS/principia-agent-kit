package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func hermetic(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(EnvConfigPath, filepath.Join(dir, "config.toml"))
	t.Setenv(EnvDataHome, dir)
	return dir
}

// R7 — the chain id is generated once and NEVER regenerated: reload finds
// it, and re-saving keeps it byte-stable.
func TestChainIDPinnedInConfig(t *testing.T) {
	dir := hermetic(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.ChainID != "" {
		t.Fatalf("fresh config must not carry a chain id")
	}
	id1, err := cfg.EnsureChainID()
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if !strings.HasPrefix(id1, "chn_") || len(id1) != len("chn_")+16 {
		t.Fatalf("chain id shape: %q", id1)
	}

	reloaded, err := Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	id2, err := reloaded.EnsureChainID()
	if err != nil {
		t.Fatalf("ensure again: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("chain id regenerated across runs: %s vs %s (ledger R7)", id1, id2)
	}

	// A regenerated config file under a LOST buffer is still the same id —
	// the file on disk must carry it.
	raw, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(raw), "chain_id = \""+id1+"\"") {
		t.Fatalf("chain id not persisted in config.toml:\n%s", raw)
	}
}

func TestRoundTrip(t *testing.T) {
	hermetic(t)
	cfg := &Config{
		ChainID:          "chn_0123456789abcdef",
		WatermarkSeq:     42,
		DroppedReceipts:  7,
		SyncConsented:    true,
		Organization:     "org_abc",
		EvaluatorBaseURL: "https://staging.example.com",
		BufferPath:       "/data/receipts.jsonl",
		ConnectTimeoutMS: 1500,
		OverallTimeoutMS: 4000,
		BufferCapBytes:   1024,
		Extra:            map[string]string{"future_key": "keep me"},
	}
	if err := cfg.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.ChainID != cfg.ChainID || got.WatermarkSeq != 42 || got.DroppedReceipts != 7 ||
		!got.SyncConsented || got.Organization != "org_abc" ||
		got.EvaluatorBaseURL != "https://staging.example.com" ||
		got.BufferPath != "/data/receipts.jsonl" ||
		got.ConnectTimeoutMS != 1500 || got.OverallTimeoutMS != 4000 || got.BufferCapBytes != 1024 {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if got.Extra["future_key"] != "keep me" {
		t.Fatalf("unknown keys must survive a rewrite (additive config), got %+v", got.Extra)
	}
	if err := got.Save(); err != nil {
		t.Fatalf("resave: %v", err)
	}
	again, _ := Load()
	if again.Extra["future_key"] != "keep me" {
		t.Fatalf("unknown keys lost on second save")
	}
}

func TestMalformedConfigFailsLoud(t *testing.T) {
	dir := hermetic(t)
	// A config that gates enforcement posture must not half-read.
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("this line has no equals sign\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Load(); err == nil {
		t.Fatalf("malformed config must fail loud, not silently default")
	}
}

// R7 hardening — Save refuses to swap the chain id under an existing
// config, so a stray writer (a test that forgot hermetic scoping, a buggy
// caller) cannot silently replace the machine's chain. Before this guard,
// rotation-test fixtures clobbered the real config twice (2026-12-18,
// 2026-12-22); with it, those writes are refused.
func TestSaveRefusesChainIDSwap(t *testing.T) {
	dir := hermetic(t)
	first := &Config{ChainID: "chn_0123456789abcdef", BufferPath: filepath.Join(dir, "receipts.jsonl")}
	if err := first.Save(); err != nil {
		t.Fatalf("initial save: %v", err)
	}

	stranger := &Config{ChainID: "chn_fedcba9876543210", BufferPath: filepath.Join(dir, "receipts.jsonl")}
	if err := stranger.Save(); err == nil {
		t.Fatalf("save with a different chain id must be refused (ledger R7)")
	} else if !strings.Contains(err.Error(), "never changes in place") {
		t.Fatalf("refusal must carry the R7 remediation, got: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !strings.Contains(string(raw), "chn_0123456789abcdef") || strings.Contains(string(raw), "chn_fedcba9876543210") {
		t.Fatalf("refused save must leave the original config intact:\n%s", raw)
	}

	// An empty chain id over an existing one would strip the pin and make
	// the next EnsureChainID mint a second chain — same refusal.
	anonymous := &Config{BufferPath: filepath.Join(dir, "receipts.jsonl")}
	if err := anonymous.Save(); err == nil {
		t.Fatalf("save with an empty chain id over an existing one must be refused")
	}

	// Same-chain re-save stays allowed (the watermark cursor path).
	if err := first.Save(); err != nil {
		t.Fatalf("same-chain re-save: %v", err)
	}

	// Garbage is not protected: it already fails loud at Load, and saving
	// over it is the repair path.
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("this line has no equals sign\n"), 0o600); err != nil {
		t.Fatalf("write garbage: %v", err)
	}
	if err := stranger.Save(); err != nil {
		t.Fatalf("save over unparsable file must proceed (repair path): %v", err)
	}

	// A pre-chain config (no chain_id line) is bootstrap territory: saving
	// over it is allowed, and EnsureChainID then pins the fresh chain.
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("watermark_seq = 3\n"), 0o600); err != nil {
		t.Fatalf("write pre-chain config: %v", err)
	}
	boot, err := Load()
	if err != nil {
		t.Fatalf("load pre-chain config: %v", err)
	}
	if boot.ChainID != "" {
		t.Fatalf("pre-chain config must not carry a chain id, got %q", boot.ChainID)
	}
	if _, err := boot.EnsureChainID(); err != nil {
		t.Fatalf("ensure chain over pre-chain config: %v", err)
	}
}

func TestDefaults(t *testing.T) {
	dir := hermetic(t)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.EvaluatorBaseURL != "https://eval.principiaos.com" {
		t.Fatalf("base url default: %s", cfg.EvaluatorBaseURL)
	}
	if cfg.ConnectTimeoutMS != DefaultConnectTimeoutMS || cfg.OverallTimeoutMS != DefaultOverallTimeoutMS {
		t.Fatalf("budget defaults: %+v", cfg)
	}
	if cfg.BufferCapBytes != DefaultBufferCapBytes {
		t.Fatalf("cap default: %d", cfg.BufferCapBytes)
	}
	want := filepath.Join(dir, "receipts.jsonl")
	if cfg.BufferPath != want {
		t.Fatalf("buffer path default %q, want %q", cfg.BufferPath, want)
	}
}

// R6 — budgets are clamped under the hook runtime timeout, never rejected
// (a loud config error would block every call over a nit).
func TestBudgetClamping(t *testing.T) {
	dir := hermetic(t)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"),
		[]byte("connect_timeout_ms = 30000\noverall_timeout_ms = 30000\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.OverallTimeoutMS > MaxOverallTimeoutMS {
		t.Fatalf("overall budget %d exceeds the runtime-timeout ceiling %d", cfg.OverallTimeoutMS, MaxOverallTimeoutMS)
	}
	if cfg.ConnectTimeoutMS > cfg.OverallTimeoutMS {
		t.Fatalf("connect budget %d exceeds overall %d", cfg.ConnectTimeoutMS, cfg.OverallTimeoutMS)
	}
}

func TestTOMLSubset(t *testing.T) {
	kv, err := parseTOMLSubset("# comment\nchain_id = \"chn_x\"\nwatermark_seq = 3\nsync_consented = true\nquoted = \"line\\nbreak and \\\"quote\\\"\"\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if kv["chain_id"] != "chn_x" || kv["watermark_seq"] != "3" || kv["sync_consented"] != "true" || kv["quoted"] != "line\nbreak and \"quote\"" {
		t.Fatalf("kv: %+v", kv)
	}
	for _, bad := range []string{
		"chain_id = \"unterminated",
		"table = {a=1}",
		"arr = [1,2]",
		"= nokey",
		"key = ",
		"key = str with space",
	} {
		if _, err := parseTOMLSubset(bad); err == nil {
			t.Errorf("subset parser accepted %q", bad)
		}
	}
}
