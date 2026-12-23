// Package cli wires the `principia` commands. The check command is the
// hot path (docs/cli-design.md §6.3): parse hook stdin (this adapter is
// the only place the Claude Code wire shape is known — ledger R12),
// extract, evaluate or shadow, append a receipt on every path, render per
// the single §9 translation in internal/evaluate.
package cli

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
	"github.com/PrincipiaOS/principia-agent-kit/internal/declared"
	"github.com/PrincipiaOS/principia-agent-kit/internal/evaluate"
	"github.com/PrincipiaOS/principia-agent-kit/internal/extract"
	"github.com/PrincipiaOS/principia-agent-kit/internal/hookspec"
	"github.com/PrincipiaOS/principia-agent-kit/internal/receipts"
)

// Identity constants for the evaluate request (delta 9).
const (
	IdentityVendor = "principia-cli"
	IdentityAgent  = "claude-code"
)

// maxHookInput caps hook stdin. Hook payloads are small; a runaway writer
// must not read as a hang.
const maxHookInput = 1 << 20

// agentShape pins the --agent host identity: a lowercase slug a receipt
// viewer can tell apart at a glance (`^[a-z][a-z0-9-]{0,31}$`).
var agentShape = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// knownTriggers are the trigger-claim values the receipt carries verbatim.
// The check is tolerate-and-strip, NOT fail-closed: the trigger is
// metadata, and blocking calls over metadata contradicts the calm-failure
// posture (an unknown future host value degrades to claim-omission).
var knownTriggers = map[string]bool{
	"user":      true,
	"cron":      true,
	"heartbeat": true,
	"memory":    true,
}

// checkOptions carries the host-identity flags threaded through the
// pipeline: agent fills evaluate-request identity.agent and the receipt's
// Identity.Agent; trigger lands in both Claims maps. Empty agent = the
// claude-code default; empty trigger = claim omitted.
type checkOptions struct {
	agent   string
	trigger string
}

// RunCheck executes `principia check` and returns the process exit code —
// the §9 wrapper contract's exit side. Output: exit 0 + decision JSON on
// stdout, or exit 2 + explanation on stderr. args are the post-`check`
// command-line arguments (--agent/--trigger; unknown flags are a usage
// error, exit 2, no receipt).
func RunCheck(args []string, stdin io.Reader, stdout, stderr io.Writer) (exit int) {
	started := time.Now()

	// cfg and opts are hoisted so the panic recovery can write the §9
	// receipt for panics that happen after config load (nil = pre-load,
	// where no chain id exists and the config error itself surfaced). opts
	// is sanitized before use there: parseCheckArgs mutates it in place, so
	// a defect panicking mid-parse must not write an unvalidated value into
	// the tamper-evident ledger.
	var cfg *config.Config
	var opts checkOptions

	defer func() {
		// §9 row five: a bug or panic blocks fail-closed — it must never
		// become an allow by crashing through the render step.
		if r := recover(); r != nil {
			d := evaluate.Translate(evaluate.Input{Panic: fmt.Errorf("%v", r)})
			emitDecision(d, stdout, stderr)
			writeFailureReceipt(cfg, d, started, sanitizeOpts(opts))
			exit = d.ExitCode
		}
	}()

	loaded, err := config.Load()
	if err != nil {
		// Config gates the enforcement posture; a half-read config must
		// fail loud and closed rather than guess.
		d := evaluate.Translate(evaluate.Input{Panic: fmt.Errorf("config unusable: %v", err)})
		emitDecision(d, stdout, stderr)
		// No chain id without config — a receipt cannot be written; the
		// drop is visible by the config error itself.
		return d.ExitCode
	}
	cfg = loaded

	// Flag parsing and validation sit AFTER config load (so the pipeline —
	// and its receipt chain — exists) and BEFORE the stdin read (so a bad
	// value reaches the §9 translation and lands as exit 2 + receipt
	// malformed_input, not as a silent block).
	parsed, usageErr := parseCheckArgs(args, stderr)
	opts = parsed
	if usageErr != nil {
		// Usage-error class: unknown flag / missing flag value / stray
		// positional. Exit 2 with usage, NO receipt — the second
		// documented receipt-less carve-out (config-unusable is the
		// first; docs/ARCHITECTURE.md). This path never occurs from the
		// OpenClaw plugin (which sends exactly --agent/--trigger), and
		// the adapter maps any exit 2 to a block, so fail-closed holds
		// at the host layer regardless.
		return 2
	}
	if opts.agent == "" {
		opts.agent = os.Getenv(config.EnvAgent)
	}
	if opts.agent != "" && !agentShape.MatchString(opts.agent) {
		// The agent identity gates enforcement-side attribution, so an
		// invalid value is fail-closed like any malformed input — via the
		// one translation function, keeping exit code and receipt in step.
		d := evaluate.Translate(evaluate.Input{
			MalformedStdin: fmt.Errorf("invalid --agent value %q (want lowercase slug)", opts.agent),
		})
		emitDecision(d, stdout, stderr)
		// Zero opts: the invalid value must never enter the receipt.
		writeFailureReceipt(cfg, d, started, checkOptions{})
		return d.ExitCode
	}
	if opts.trigger == "" {
		opts.trigger = os.Getenv(config.EnvTrigger)
	}
	if opts.trigger != "" && !knownTriggers[opts.trigger] {
		// Tolerate-and-strip (deliberately not fail-closed — see
		// knownTriggers).
		opts.trigger = ""
	}

	body, err := io.ReadAll(io.LimitReader(stdin, maxHookInput))
	hook, perr := hookspec.ParseHookInput(body)
	if err != nil {
		perr = err
	}
	if perr != nil {
		d := evaluate.Translate(evaluate.Input{MalformedStdin: perr})
		emitDecision(d, stdout, stderr)
		writeFailureReceipt(cfg, d, started, opts)
		return d.ExitCode
	}

	ext, xerr := extract.Extract(extract.Input{Tool: hook.ToolName, Input: hook.ToolInput, Cwd: hook.Cwd, Host: opts.agent})
	if xerr != nil {
		d := evaluate.Translate(evaluate.Input{ExtractionFailed: xerr})
		writeExtractionReceipt(cfg, hook, ext, d, started, opts)
		return emitDecision(d, stdout, stderr)
	}

	token := config.EvaluatorToken()
	if token == "" {
		// §6.3 step 3: shadow mode — allowed, labeled, zero network.
		d := evaluate.Translate(evaluate.Input{Shadow: true})
		writeShadowReceipt(cfg, hook, ext, started, opts)
		return emitDecision(d, stdout, stderr)
	}

	// §6.3 step 5: authenticated — evaluate, map, receipt, emit (the
	// receipt lands before the emit, per §6.3's order of operations).
	//
	// Policy-set-declared extraction (principia-backend
	// docs/policy-set-declared-extraction.md): pre-ship the pinned policy's
	// declared paths from the local cache; on an unresolved-input deny,
	// learn them from needs_input and retry once. One receipt per
	// invocation either way; one call_ref ties the attempts together in the
	// decision ledger.
	_, dataDir := config.Paths()
	businessUnit := config.BusinessUnitID
	idx := declared.Load(dataDir)
	if learned := idx.PathsFor(businessUnit, ext.Tool); len(learned) > 0 {
		mergeDeclared(ext, hook.ToolInput, learned)
	}

	// One overall deadline across both sends: the retry inherits the
	// remaining budget instead of a fresh one, so the learn path cannot
	// double the worst-case wall clock against a fixed host deadline.
	ctx, cancel := context.WithTimeout(
		context.Background(),
		time.Duration(cfg.OverallTimeoutMS)*time.Millisecond,
	)
	defer cancel()

	callRef := newCallRef()
	req := buildEvaluateRequest(cfg, hook, ext, opts)
	req.CallRef = callRef
	client := evaluate.NewClient(cfg.EvaluatorBaseURL, token, evaluate.Budgets{
		Connect: time.Duration(cfg.ConnectTimeoutMS) * time.Millisecond,
		Overall: time.Duration(cfg.OverallTimeoutMS) * time.Millisecond,
	})

	// The receipt must pair the recorded digest with the send that
	// produced the recorded verdict: send #1's digest survives a failed
	// retry even though the merge already widened the arguments.
	decisionDigest, derr := ext.Digest()
	if derr != nil {
		panic(fmt.Errorf("request digest: %v", derr))
	}
	resp, callErr := client.Evaluate(ctx, req)

	// One retry, never a loop: send again only when the deny names paths
	// the first send did not carry AND the raw tool input can supply at
	// least one of them. A still-unresolvable path after the retry is the
	// honest final verdict.
	var learned []string
	if callErr == nil && resp != nil && resp.Verdict == hookspec.VerdictDeny &&
		len(resp.NeedsInput) > 0 && len(resp.NeedsInput) <= extract.MaxDeclaredPaths {
		learned = resp.NeedsInput
		argsBeforeRetry := deepCopyMap(ext.Arguments)
		if mergeDeclared(ext, hook.ToolInput, resp.NeedsInput) {
			retry := buildEvaluateRequest(cfg, hook, ext, opts)
			retry.CallRef = callRef
			if retried, retryErr := client.Evaluate(ctx, retry); retryErr == nil {
				resp = retried
				decisionDigest, derr = ext.Digest()
				if derr != nil {
					panic(fmt.Errorf("request digest: %v", derr))
				}
			} else {
				// The retry failed to produce a verdict: pair send #1's
				// recorded verdict with send #1's digest AND arguments.
				ext.Arguments = argsBeforeRetry
			}
		}
	}
	if callErr == nil && resp != nil && idx.Observe(resp.PolicyDigest, businessUnit, ext.Tool, learned) {
		_ = idx.Save(dataDir) // a cache write failure costs one retry next call
	}

	d := evaluate.Translate(evaluate.Input{Response: resp, CallErr: callErr})
	writeDecisionReceipt(cfg, hook, ext, decisionDigest, resp, d, started, opts)
	return emitDecision(d, stdout, stderr)
}

// mergeDeclared ships declared argument paths from the raw tool input into
// the extraction's Arguments, returning whether at least one path added a
// value the extraction had not already shipped — the retry is only worth a
// second round trip when the evaluator will see something new. Every error
// degrades to "nothing merged": a broken declared list must never fail the
// call.
func mergeDeclared(ext *extract.Extraction, input map[string]any, paths []string) bool {
	if ext == nil || len(paths) == 0 || len(paths) > extract.MaxDeclaredPaths {
		return false
	}
	fresh := make([]string, 0, len(paths))
	for _, path := range paths {
		// ResolvesArgumentPath walks any map the way the evaluator does, so
		// it works identically on the raw tool input and on the
		// Arguments-shaped extraction output.
		if path != "" &&
			!extract.ResolvesArgumentPath(ext.Arguments, path) &&
			extract.ResolvesArgumentPath(input, path) {
			fresh = append(fresh, path)
		}
	}
	if len(fresh) == 0 {
		return false
	}
	resolved, err := extract.DeclaredArguments(input, fresh)
	if err != nil || len(resolved) == 0 {
		return false
	}
	if ext.Arguments == nil {
		ext.Arguments = map[string]any{}
	}
	extract.MergeArguments(ext.Arguments, resolved)
	return true
}

// newCallRef mints the id the evaluate contract carries as call_ref —
// random per invocation, so identical repeat calls never collide, and the
// decision ledger's per-attempt records collapse on it at read time. Mint
// failure leaves it empty: the field is optional.
func newCallRef() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		return ""
	}
	return hex.EncodeToString(b[:])
}

// deepCopyMap copies the map skeleton, sharing leaf values (they are never
// mutated in place — merges only replace entries).
func deepCopyMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for key, value := range src {
		if m, ok := value.(map[string]any); ok {
			out[key] = deepCopyMap(m)
			continue
		}
		out[key] = value
	}
	return out
}

// parseCheckArgs reads the post-`check` arguments. Two flag forms each
// (--flag value, --flag=value), last occurrence wins. Anything else —
// unknown flags, check-level --help, missing flag values, stray
// positionals — is a usage error (nil opts, non-nil error): exit 2, no
// receipt.
func parseCheckArgs(args []string, stderr io.Writer) (checkOptions, error) {
	var opts checkOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := arg, "", false
		if eq := strings.Index(arg, "="); eq != -1 {
			name, value, hasValue = arg[:eq], arg[eq+1:], true
		}
		switch name {
		case "--agent":
			if !hasValue {
				if i+1 >= len(args) {
					fmt.Fprintf(stderr, "principia: --agent requires a value\n")
					CheckUsage(stderr)
					return opts, fmt.Errorf("usage error")
				}
				i++
				value = args[i]
			}
			opts.agent = value
		case "--trigger":
			if !hasValue {
				if i+1 >= len(args) {
					fmt.Fprintf(stderr, "principia: --trigger requires a value\n")
					CheckUsage(stderr)
					return opts, fmt.Errorf("usage error")
				}
				i++
				value = args[i]
			}
			opts.trigger = value
		case "--help", "-h":
			fmt.Fprintf(stderr, "principia: check takes no --help; see usage below\n")
			CheckUsage(stderr)
			return opts, fmt.Errorf("usage error")
		default:
			if strings.HasPrefix(name, "-") {
				fmt.Fprintf(stderr, "principia: unknown flag %q for check\n", arg)
			} else {
				fmt.Fprintf(stderr, "principia: unexpected argument %q for check\n", arg)
			}
			CheckUsage(stderr)
			return opts, fmt.Errorf("usage error")
		}
	}
	return opts, nil
}

// CheckUsage renders the check-scoped flags (the top-level usage lives in
// cmd/principia; this copy is what the check usage errors print).
func CheckUsage(w io.Writer) {
	fmt.Fprintf(w, `usage: principia check [--agent <slug>] [--trigger <value>]

  --agent <slug>      host identity on the evaluate request + receipt
                      (default claude-code; env PRINCIPIA_AGENT)
  --trigger <value>   run-trigger claim: user|cron|heartbeat|memory; unknown
                      values are dropped, never blocked (env PRINCIPIA_TRIGGER)

Hook JSON on stdin → verdict; exit codes per cli-design.md §9.
`)
}

func buildEvaluateRequest(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, opts checkOptions) *hookspec.EvaluateRequest {
	digest, derr := ext.Digest()
	if derr != nil {
		// The digest is derived from already-validated fields; failure
		// here is a defect, surfaced as a panic the deferred handler
		// renders fail-closed.
		panic(fmt.Errorf("request digest: %v", derr))
	}
	claims := map[string]any{"business_unit_id": config.BusinessUnitID}
	if opts.trigger != "" {
		claims["trigger"] = opts.trigger
	}
	return &hookspec.EvaluateRequest{
		Identity: hookspec.Identity{
			Vendor:       IdentityVendor,
			Organization: cfg.Organization,
			Agent:        agentOrDefault(opts),
			Session:      hook.SessionID,
			Claims:       claims,
		},
		Request: hookspec.RequestMeta{
			Method: ext.Method,
			Host:   ext.Host,
			Path:   ext.Path,
			Query:  ext.Query,
			Digest: digest,
			Tool:   ext.Tool,
		},
		Arguments: ext.Arguments,
	}
}

// agentOrDefault resolves the identity default: an unset --agent (and env)
// stays claude-code — the pre-phase-B behavior, unchanged.
func agentOrDefault(opts checkOptions) string {
	if opts.agent == "" {
		return IdentityAgent
	}
	return opts.agent
}

// sanitizeOpts defensively drops any flag value that did not pass
// validation, so the panic-recovery path can never write a raw --agent /
// --trigger value into the tamper-evident ledger even if a defect panicked
// mid-parse. Valid values pass through — the panic receipt must still
// attribute to the calling host.
func sanitizeOpts(opts checkOptions) checkOptions {
	if !agentShape.MatchString(opts.agent) {
		opts.agent = ""
	}
	if !knownTriggers[opts.trigger] {
		opts.trigger = ""
	}
	return opts
}

// emitDecision renders the §9 "Wrapper emits" column: exit 0 gets the
// decision JSON on stdout; exit 2 gets the calm stderr explanation only.
// A failed or short stdout write on an exit-0 row falls back to exit 2 —
// the hooks runtime treats "no output, exit 0" as proceed, and this is the
// one place a verdict could render as an allow. (The receipt, written
// before the emit, carries the policy verdict; the render failure blocks
// the call.)
func emitDecision(d evaluate.Decision, stdout, stderr io.Writer) int {
	if d.ExitCode == 0 {
		out := hookspec.RenderHookOutput(d.Permission, d.Reason)
		out = append(out, '\n')
		if _, err := stdout.Write(out); err != nil {
			fmt.Fprintf(stderr, "principia: call blocked (%s): decision render failed: %v", receipts.CodeInternal, err)
			return 2
		}
		return 0
	}
	if d.Stderr != "" {
		fmt.Fprintln(stderr, d.Stderr)
	}
	return d.ExitCode
}

// receiptDraft carries the fields every receipt path shares. The host
// identity comes from opts (claude-code default); the trigger claim rides
// along only when a known value was supplied.
func receiptDraft(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, started time.Time, opts checkOptions) (*receipts.Record, error) {
	rec := &receipts.Record{
		Identity: receipts.Identity{
			Vendor:       IdentityVendor,
			Organization: cfg.Organization,
			Agent:        agentOrDefault(opts),
			Session:      hook.SessionID,
		},
		Method: "unknown",
	}
	if opts.trigger != "" {
		rec.Identity.Claims = map[string]any{"trigger": opts.trigger}
	}
	if ext != nil {
		digest, err := ext.Digest()
		if err != nil {
			return nil, err
		}
		rec.RequestDigest = digest
		rec.Method = ext.Method
		rec.Host = ext.Host
		rec.Path = ext.Path
		rec.Tool = ext.Tool
		rec.Arguments = ext.Arguments
	}
	rec.LatencyMS = float64(time.Since(started).Microseconds()) / 1000.0
	return rec, nil
}

// appendReceipt never blocks or denies the call (ledger R13): a failure is
// counted (persisted for `status`) and swallowed — the verdict is already
// in hand.
func appendReceipt(cfg *config.Config, rec *receipts.Record) {
	chainID, err := cfg.EnsureChainID()
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	buf, err := receipts.Open(cfg.BufferPath, chainID, receipts.Options{Config: cfg, Watermark: cfg.WatermarkSeq})
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	defer buf.Close()
	// Append already counts and persists its own failure (R13); counting
	// here too would double-book the drop in `status`.
	_ = buf.Append(rec)
}

func countOrphanDrop(cfg *config.Config) {
	cfg.DroppedReceipts++
	_ = cfg.Save()
}

func writeShadowReceipt(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, started time.Time, opts checkOptions) {
	rec, err := receiptDraft(cfg, hook, ext, started, opts)
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	rec.Verdict = "allow"
	rec.Code = receipts.CodeShadow
	rec.Shadow = true
	appendReceipt(cfg, rec)
}

func writeExtractionReceipt(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, d evaluate.Decision, started time.Time, opts checkOptions) {
	rec, err := receiptDraft(cfg, hook, nil, started, opts)
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	rec.Tool = hook.ToolName // the tool is known even though extraction failed
	rec.Verdict = "deny"
	rec.Code = receipts.CodeExtractionFailed
	rec.Rule = "extraction_failed"
	rec.Reason = d.Reason
	appendReceipt(cfg, rec)
}

func writeFailureReceipt(cfg *config.Config, d evaluate.Decision, started time.Time, opts checkOptions) {
	if cfg == nil {
		return // no config: no chain id to write under; the config error itself surfaced
	}
	rec, err := receiptDraft(cfg, &hookspec.HookInput{}, nil, started, opts)
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	rec.Verdict = "deny"
	rec.Code = d.ReceiptCode
	rec.Reason = d.Stderr
	appendReceipt(cfg, rec)
}

func writeDecisionReceipt(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, requestDigest string, resp *hookspec.EvaluateResponse, d evaluate.Decision, started time.Time, opts checkOptions) {
	rec, err := receiptDraft(cfg, hook, ext, started, opts)
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	// The caller supplies the digest of the send that produced resp: a
	// failed needs-input retry leaves ext carrying the retry's widened
	// arguments while resp still records send #1's verdict.
	if requestDigest != "" {
		rec.RequestDigest = requestDigest
	}
	rec.Code = d.ReceiptCode
	// Receipt verdict follows the §9 row's effect: exit-0 rows carry the
	// rendered permission; exit-2 rows block, recorded as a deny with the
	// failure code (exgress semantics: evaluator failures are fail-closed
	// denials, not policy verdicts of their own).
	if d.Permission != "" {
		rec.Verdict = d.Permission
	} else {
		rec.Verdict = "deny"
	}
	if resp != nil {
		rec.Rule = resp.Rule
		rec.Reason = resp.Reason
		rec.CorrectiveAction = resp.CorrectiveAction
		rec.PolicyVersion = resp.PolicyVersion
		rec.PolicyDigest = resp.PolicyDigest
		rec.Outcome = resp.Outcome
	} else if d.Stderr != "" {
		// CallErr paths (quota, unreachable, garbage): the receipt must
		// keep enough to distinguish a timeout from a 500 later — the
		// rendered block line carries exactly that.
		rec.Reason = d.Stderr
	}
	appendReceipt(cfg, rec)
}
