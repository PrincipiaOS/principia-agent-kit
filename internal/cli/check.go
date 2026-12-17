// Package cli wires the `principia` commands. The check command is the
// hot path (docs/cli-design.md §6.3): parse hook stdin (this adapter is
// the only place the Claude Code wire shape is known — ledger R12),
// extract, evaluate or shadow, append a receipt on every path, render per
// the single §9 translation in internal/evaluate.
package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/mgowtam/principia-agent-kit/internal/config"
	"github.com/mgowtam/principia-agent-kit/internal/evaluate"
	"github.com/mgowtam/principia-agent-kit/internal/extract"
	"github.com/mgowtam/principia-agent-kit/internal/hookspec"
	"github.com/mgowtam/principia-agent-kit/internal/receipts"
)

// Identity constants for the evaluate request (delta 9).
const (
	IdentityVendor = "principia-cli"
	IdentityAgent  = "claude-code"
)

// maxHookInput caps hook stdin. Hook payloads are small; a runaway writer
// must not read as a hang.
const maxHookInput = 1 << 20

// RunCheck executes `principia check` and returns the process exit code —
// the §9 wrapper contract's exit side. Output: exit 0 + decision JSON on
// stdout, or exit 2 + explanation on stderr.
func RunCheck(stdin io.Reader, stdout, stderr io.Writer) (exit int) {
	started := time.Now()

	// cfg is hoisted so the panic recovery can write the §9 receipt for
	// panics that happen after config load (nil = pre-load, where no chain
	// id exists and the config error itself surfaced).
	var cfg *config.Config

	defer func() {
		// §9 row five: a bug or panic blocks fail-closed — it must never
		// become an allow by crashing through the render step.
		if r := recover(); r != nil {
			d := evaluate.Translate(evaluate.Input{Panic: fmt.Errorf("%v", r)})
			emitDecision(d, stdout, stderr)
			writeFailureReceipt(cfg, d, started)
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

	body, err := io.ReadAll(io.LimitReader(stdin, maxHookInput))
	hook, perr := hookspec.ParseHookInput(body)
	if err != nil {
		perr = err
	}
	if perr != nil {
		d := evaluate.Translate(evaluate.Input{MalformedStdin: perr})
		emitDecision(d, stdout, stderr)
		writeFailureReceipt(cfg, d, started)
		return d.ExitCode
	}

	ext, xerr := extract.Extract(extract.Input{Tool: hook.ToolName, Input: hook.ToolInput, Cwd: hook.Cwd})
	if xerr != nil {
		d := evaluate.Translate(evaluate.Input{ExtractionFailed: xerr})
		writeExtractionReceipt(cfg, hook, ext, d, started)
		return emitDecision(d, stdout, stderr)
	}

	token := config.EvaluatorToken()
	if token == "" {
		// §6.3 step 3: shadow mode — allowed, labeled, zero network.
		d := evaluate.Translate(evaluate.Input{Shadow: true})
		writeShadowReceipt(cfg, hook, ext, started)
		return emitDecision(d, stdout, stderr)
	}

	// §6.3 step 5: authenticated — evaluate, map, receipt, emit (the
	// receipt lands before the emit, per §6.3's order of operations).
	req := buildEvaluateRequest(cfg, hook, ext)
	client := evaluate.NewClient(cfg.EvaluatorBaseURL, token, evaluate.Budgets{
		Connect: time.Duration(cfg.ConnectTimeoutMS) * time.Millisecond,
		Overall: time.Duration(cfg.OverallTimeoutMS) * time.Millisecond,
	})
	resp, callErr := client.Evaluate(context.Background(), req)

	d := evaluate.Translate(evaluate.Input{Response: resp, CallErr: callErr})
	writeDecisionReceipt(cfg, hook, ext, resp, d, started)
	return emitDecision(d, stdout, stderr)
}

func buildEvaluateRequest(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction) *hookspec.EvaluateRequest {
	digest, derr := ext.Digest()
	if derr != nil {
		// The digest is derived from already-validated fields; failure
		// here is a defect, surfaced as a panic the deferred handler
		// renders fail-closed.
		panic(fmt.Errorf("request digest: %v", derr))
	}
	return &hookspec.EvaluateRequest{
		Identity: hookspec.Identity{
			Vendor:       IdentityVendor,
			Organization: cfg.Organization,
			Agent:        IdentityAgent,
			Session:      hook.SessionID,
			Claims:       map[string]any{"business_unit_id": config.BusinessUnitID},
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

// receiptDraft carries the fields every receipt path shares.
func receiptDraft(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, started time.Time) (*receipts.Record, error) {
	rec := &receipts.Record{
		Identity: receipts.Identity{
			Vendor:       IdentityVendor,
			Organization: cfg.Organization,
			Agent:        IdentityAgent,
			Session:      hook.SessionID,
		},
		Method: "unknown",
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

func writeShadowReceipt(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, started time.Time) {
	rec, err := receiptDraft(cfg, hook, ext, started)
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	rec.Verdict = "allow"
	rec.Code = receipts.CodeShadow
	rec.Shadow = true
	appendReceipt(cfg, rec)
}

func writeExtractionReceipt(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, d evaluate.Decision, started time.Time) {
	rec, err := receiptDraft(cfg, hook, nil, started)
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

func writeFailureReceipt(cfg *config.Config, d evaluate.Decision, started time.Time) {
	if cfg == nil {
		return // no config: no chain id to write under; the config error itself surfaced
	}
	rec, err := receiptDraft(cfg, &hookspec.HookInput{}, nil, started)
	if err != nil {
		countOrphanDrop(cfg)
		return
	}
	rec.Verdict = "deny"
	rec.Code = d.ReceiptCode
	rec.Reason = d.Stderr
	appendReceipt(cfg, rec)
}

func writeDecisionReceipt(cfg *config.Config, hook *hookspec.HookInput, ext *extract.Extraction, resp *hookspec.EvaluateResponse, d evaluate.Decision, started time.Time) {
	rec, err := receiptDraft(cfg, hook, ext, started)
	if err != nil {
		countOrphanDrop(cfg)
		return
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
