// Package config loads and persists the CLI's only local state file
// (docs/cli-design.md §7): ~/.config/principia/config.toml. It carries the
// machine-scoped chain id (never regenerated — ledger R7), the sync
// watermark cursor, the sync consent flag, and the network budgets.
//
// The file is a flat `key = value` TOML subset (strings, integers, booleans,
// comments) written and parsed by this package — stdlib-first, no TOML
// dependency. Unknown keys are preserved on rewrite so additive config from
// newer versions never corrupts on an older binary's save.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Default network budgets (cli-design.md §4.1 delta 6): fail fast well under
// the ~10 s hook timeout so ordinary failures exit 2 before the runtime kill.
const (
	DefaultConnectTimeoutMS = 2000
	DefaultOverallTimeoutMS = 5000

	// MaxOverallTimeoutMS clamps the configurable budgets under the ~10 s
	// hook runtime timeout (ledger R6: a budget at or past the runtime
	// kill converts a slow evaluator into an allow — the one fail-open
	// residual must stay process-level pathology only). 8 s leaves
	// headroom for process spawn + rendering.
	MaxOverallTimeoutMS = 8000

	// DefaultBufferCapBytes is the JSONL buffer rotation cap (delta 7).
	DefaultBufferCapBytes = 16 << 20 // 16 MiB

	// BusinessUnitID is fixed for v0.1 (delta 10) — unscoped packs would
	// otherwise silently enforce nothing.
	BusinessUnitID = "personal"
)

// Environment overrides for hermetic tests and non-standard installs. The
// defaults are the §7 paths.
const (
	EnvConfigPath = "PRINCIPIA_CONFIG_PATH"
	EnvDataHome   = "PRINCIPIA_DATA_HOME"

	// EnvEvaluatorToken is the phase-1 credential seam. `login` (backend
	// §4.4) replaces it with the OS keychain + 0600 file fallback; the env
	// var keeps check testable against a live evaluator before pairing
	// exists. Never logged, never rendered (§10: fingerprints only).
	EnvEvaluatorToken = "PRINCIPIA_EVALUATOR_TOKEN"

	// EnvAgent is the --agent flag's env fallback: the calling host's
	// identity on the evaluate request and receipt (e.g. claude-code,
	// openclaw). EnvTrigger is --trigger's fallback: the run trigger
	// (user/cron/heartbeat/memory) carried as an identity claim. Both are
	// read only when the flag is absent.
	EnvAgent   = "PRINCIPIA_AGENT"
	EnvTrigger = "PRINCIPIA_TRIGGER"
)

// Config is the on-disk state. Field order matters: Save writes it in this
// order, one `key = value` line each.
type Config struct {
	// ChainID is the machine-scoped receipt chain id, generated at first
	// run and NEVER regenerated — not on rotation, buffer loss, or
	// reinstall (§7, ledger R7: the server dedupes on chain_id + seq).
	ChainID string

	// WatermarkSeq is the sync cursor: receipts with seq ≤ WatermarkSeq are
	// uploaded. It advances only after a successful upload batch (FR-A7).
	WatermarkSeq uint64

	// DroppedReceipts counts receipts lost to rotation overflow (unsynced
	// records alone exceeding the cap — the single bounded-disk exception
	// to FR-A7, delta 7) and to failed appends (ledger R13). Surfaced loud
	// in `status`.
	DroppedReceipts uint64

	// SyncConsented records the delta-8 consent decision: first `sync`
	// prompts; --yes persists true here. Shadow receipts include extracted
	// arguments, so nothing uploads before this is true.
	SyncConsented bool

	// Organization is the org id learned at pairing (delta 9). Informational
	// only — tenancy is server-authoritative from the evt_ token. Empty
	// until pairing exists; settable by hand for local testing.
	Organization string

	// EvaluatorBaseURL defaults to the production evaluator; a staging
	// variant is a config edit (§5.1).
	EvaluatorBaseURL string

	// BufferPath is the JSONL receipt buffer (the one permitted local file
	// besides config — NFR-A3).
	BufferPath string

	ConnectTimeoutMS int
	OverallTimeoutMS int

	// BufferCapBytes is the rotation cap (delta 7).
	BufferCapBytes int64

	// Extra holds keys this version does not know, preserved on save.
	Extra map[string]string
}

// Paths resolves the config and data locations (§7), honoring the env
// overrides. dataDir is the parent of the default buffer path.
func Paths() (configPath, dataDir string) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	configPath = filepath.Join(home, ".config", "principia", "config.toml")
	dataDir = filepath.Join(home, ".local", "share", "principia")
	if v := os.Getenv(EnvConfigPath); v != "" {
		configPath = v
	}
	if v := os.Getenv(EnvDataHome); v != "" {
		dataDir = v
	}
	return configPath, dataDir
}

// Load reads the config file, returning defaults when absent. A malformed
// file is an error, not silent defaults — the config gates enforcement
// posture, so half-read state must fail loud.
func Load() (*Config, error) {
	configPath, dataDir := Paths()
	cfg := defaults(configPath, dataDir)
	raw, err := os.ReadFile(configPath)
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", configPath, err)
	}
	kv, err := parseTOMLSubset(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse config %s: %w", configPath, err)
	}
	applyKV(cfg, kv)
	if c := cfg.ChainID; c != "" && !chainIDShape.MatchString(c) {
		return nil, fmt.Errorf("config %s: chain_id %q is malformed (want chn_<16 hex>) — receipts chain under it; refusing to guess", configPath, c)
	}
	// Clamp, don't reject: a budget past the hook runtime timeout would
	// reintroduce the R6 fail-open residual on ordinary failures, but
	// failing loud here would block every call over a config nit.
	if cfg.OverallTimeoutMS > MaxOverallTimeoutMS {
		cfg.OverallTimeoutMS = MaxOverallTimeoutMS
	}
	if cfg.OverallTimeoutMS <= 0 {
		cfg.OverallTimeoutMS = DefaultOverallTimeoutMS
	}
	if cfg.ConnectTimeoutMS <= 0 || cfg.ConnectTimeoutMS > cfg.OverallTimeoutMS {
		cfg.ConnectTimeoutMS = DefaultConnectTimeoutMS
		if cfg.ConnectTimeoutMS > cfg.OverallTimeoutMS {
			cfg.ConnectTimeoutMS = cfg.OverallTimeoutMS
		}
	}
	return cfg, nil
}

// chainIDShape pins the exgress-compatible chain id format
// (chn_<16 lowercase hex>).
var chainIDShape = regexp.MustCompile(`^chn_[0-9a-f]{16}$`)

// Save writes the config atomically (temp + rename), creating parent dirs.
// It refuses to replace an existing readable config whose chain_id differs
// from c's — including replacing it with an empty one. A chain id never
// changes in place (ledger R7: regenerating one orphans the server-side
// chain under the old id), so a mismatch means the caller built a config
// from thin air — saving it would silently swap the machine's identity.
// Unparsable existing files are not protected: they already fail loud at
// Load, and a save that repairs garbage is a fix. The guard is
// check-then-act, not serialized: a concurrent writer could swap the file
// between the check and the rename. Every current caller saves a config it
// loaded from that same file, so the window is theoretical — and the
// rename stays atomic either way.
func (c *Config) Save() error {
	configPath, _ := Paths()
	if raw, err := os.ReadFile(configPath); err == nil {
		if kv, parseErr := parseTOMLSubset(string(raw)); parseErr == nil {
			if old := kv["chain_id"]; old != "" && old != c.ChainID {
				return fmt.Errorf("refusing to overwrite %s: on-disk chain_id %q != %q — a chain id never changes in place (ledger R7); delete the file to start a fresh chain deliberately",
					configPath, old, c.ChainID)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	var b strings.Builder
	write := func(key string, val any) {
		switch v := val.(type) {
		case string:
			b.WriteString(key + " = " + quoteTOML(v) + "\n")
		case uint64:
			b.WriteString(key + " = " + strconv.FormatUint(v, 10) + "\n")
		case int:
			b.WriteString(key + " = " + strconv.Itoa(v) + "\n")
		case int64:
			b.WriteString(key + " = " + strconv.FormatInt(v, 10) + "\n")
		case bool:
			b.WriteString(key + " = " + strconv.FormatBool(v) + "\n")
		}
	}
	write("chain_id", c.ChainID)
	write("watermark_seq", c.WatermarkSeq)
	write("dropped_receipts", c.DroppedReceipts)
	write("sync_consented", c.SyncConsented)
	write("organization", c.Organization)
	write("evaluator_base_url", c.EvaluatorBaseURL)
	write("buffer_path", c.BufferPath)
	write("connect_timeout_ms", c.ConnectTimeoutMS)
	write("overall_timeout_ms", c.OverallTimeoutMS)
	write("buffer_cap_bytes", c.BufferCapBytes)
	for _, k := range sortedKeys(c.Extra) {
		b.WriteString(k + " = " + quoteTOML(c.Extra[k]) + "\n")
	}
	tmp := configPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := os.Rename(tmp, configPath); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

func defaults(configPath, dataDir string) *Config {
	return &Config{
		EvaluatorBaseURL: "https://eval.principiaos.com",
		BufferPath:       filepath.Join(dataDir, "receipts.jsonl"),
		ConnectTimeoutMS: DefaultConnectTimeoutMS,
		OverallTimeoutMS: DefaultOverallTimeoutMS,
		BufferCapBytes:   DefaultBufferCapBytes,
		Extra:            map[string]string{},
	}
}

func applyKV(c *Config, kv map[string]string) {
	str := func(k string, dst *string) {
		if v, ok := kv[k]; ok {
			*dst = v
		}
	}
	intField := func(k string, dst *int) {
		if v, ok := kv[k]; ok {
			if n, err := strconv.Atoi(v); err == nil {
				*dst = n
			}
		}
	}
	u64 := func(k string, dst *uint64) {
		if v, ok := kv[k]; ok {
			if n, err := strconv.ParseUint(v, 10, 64); err == nil {
				*dst = n
			}
		}
	}
	i64 := func(k string, dst *int64) {
		if v, ok := kv[k]; ok {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				*dst = n
			}
		}
	}
	boolean := func(k string, dst *bool) {
		if v, ok := kv[k]; ok {
			if b, err := strconv.ParseBool(v); err == nil {
				*dst = b
			}
		}
	}
	known := map[string]bool{}
	for k := range kv {
		known[k] = true
	}
	str("chain_id", &c.ChainID)
	u64("watermark_seq", &c.WatermarkSeq)
	u64("dropped_receipts", &c.DroppedReceipts)
	boolean("sync_consented", &c.SyncConsented)
	str("organization", &c.Organization)
	str("evaluator_base_url", &c.EvaluatorBaseURL)
	str("buffer_path", &c.BufferPath)
	intField("connect_timeout_ms", &c.ConnectTimeoutMS)
	intField("overall_timeout_ms", &c.OverallTimeoutMS)
	i64("buffer_cap_bytes", &c.BufferCapBytes)
	for k := range known {
		if !isKnownKey(k) {
			c.Extra[k] = kv[k]
		}
	}
}

func isKnownKey(k string) bool {
	switch k {
	case "chain_id", "watermark_seq", "dropped_receipts", "sync_consented",
		"organization", "evaluator_base_url", "buffer_path",
		"connect_timeout_ms", "overall_timeout_ms", "buffer_cap_bytes":
		return true
	}
	return false
}

// EnsureChainID generates and persists the chain id on first run; existing
// values pass through untouched (ledger R7).
func (c *Config) EnsureChainID() (string, error) {
	if c.ChainID != "" {
		return c.ChainID, nil
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("chain id entropy: %w", err)
	}
	c.ChainID = "chn_" + hex.EncodeToString(b[:])
	if err := c.Save(); err != nil {
		return "", err
	}
	return c.ChainID, nil
}

// EvaluatorToken returns the phase-1 credential from the environment (""
// when unset — the caller decides the shadow branch). The keychain store
// arrives with `login`.
func EvaluatorToken() string {
	return os.Getenv(EnvEvaluatorToken)
}

// parseTOMLSubset parses flat `key = value` lines with `#` comments,
// quoted strings (\" and \\ escapes), integers, and booleans. Tables,
// arrays, and multiline values are rejected — this file is flat by design.
func parseTOMLSubset(src string) (map[string]string, error) {
	kv := map[string]string{}
	for i, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.Index(line, "=")
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: expected key = value", i+1)
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		if key == "" || val == "" {
			return nil, fmt.Errorf("line %d: empty key or value", i+1)
		}
		unquoted, err := tomlValue(val)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		kv[key] = unquoted
	}
	return kv, nil
}

func tomlValue(val string) (string, error) {
	if strings.HasPrefix(val, `"`) {
		end := -1
		var b strings.Builder
		for i := 1; i < len(val); i++ {
			ch := val[i]
			if ch == '\\' {
				if i+1 >= len(val) {
					return "", fmt.Errorf("dangling escape in string")
				}
				i++
				switch val[i] {
				case '"':
					b.WriteByte('"')
				case '\\':
					b.WriteByte('\\')
				case 'n':
					b.WriteByte('\n')
				case 't':
					b.WriteByte('\t')
				default:
					return "", fmt.Errorf("unsupported escape \\%c", val[i])
				}
				continue
			}
			if ch == '"' {
				end = i
				break
			}
			b.WriteByte(ch)
		}
		if end == -1 {
			return "", fmt.Errorf("unterminated string")
		}
		if strings.TrimSpace(val[end+1:]) != "" {
			return "", fmt.Errorf("trailing content after string")
		}
		return b.String(), nil
	}
	if strings.ContainsAny(val, `"`) {
		return "", fmt.Errorf("unexpected quote in value %q", val)
	}
	if strings.ContainsAny(val, " \t[]{}") {
		return "", fmt.Errorf("unsupported value %q (flat scalars only)", val)
	}
	return val, nil
}

func quoteTOML(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteByte(s[i])
		}
	}
	b.WriteByte('"')
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
