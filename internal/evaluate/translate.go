package evaluate

import (
	"errors"
	"fmt"

	"github.com/PrincipiaOS/principia-agent-kit/internal/hookspec"
	"github.com/PrincipiaOS/principia-agent-kit/internal/receipts"
	"github.com/PrincipiaOS/principia-agent-kit/internal/shadow"
)

// This file is the ONE implementation of the fail-closed translation layer
// (docs/cli-design.md §9 — the enforcement surface; ledger R11). The §9
// table is this function's spec; the golden cases in evaluate_test.go and
// cli's wrapper matrix derive from it. Never edit the §9 doc table without
// this function, and never this function without the table.

// Input is the pipeline state — exactly one of its fields is set (the
// check pipeline's job), and Translate maps it to the §9 row.
type Input struct {
	// MalformedStdin: hook input did not parse or lacks required fields.
	// §9 row: internal failure → exit 2, receipt malformed_input.
	MalformedStdin error
	// ExtractionFailed: the per-tool table could not classify the call.
	// §9 row: exit 0 structured deny JSON, receipt extraction_failed.
	ExtractionFailed error
	// Shadow: no evaluator token configured. §9 row: exit 0 allow JSON +
	// guidance reason, receipt shadow. Zero network happened.
	Shadow bool
	// Panic: an unexpected fault recovered in the pipeline. §9 row:
	// internal failure → exit 2, receipt internal.
	Panic error
	// Response is the parsed 200 verdict from the keyed call (with CallErr
	// nil), or nil when the call failed (CallErr set).
	Response *hookspec.EvaluateResponse
	// CallErr is the typed client failure for the keyed call: QuotaError
	// (structured 429 → its own §9 row) or anything else
	// (unreachable/timeout/non-200/garbage → evaluator_unavailable row).
	CallErr error
}

// Decision is the §9 "Wrapper emits" column.
type Decision struct {
	// ExitCode: 0 (allow or deny JSON on stdout) or 2 (fail-closed block,
	// stderr only). Claude Code blocks only on exit 2.
	ExitCode int
	// Permission is the hook envelope's permissionDecision for exit-0
	// paths ("" on exit 2 — stderr is the whole output).
	Permission string
	// Reason is the envelope's permissionDecisionReason for exit-0 paths.
	Reason string
	// Stderr is the calm exit-2 explanation.
	Stderr string
	// ReceiptCode is the receipts code for the §7 receipt every path writes.
	ReceiptCode string
}

// Translate maps one pipeline state to its §9 row. Total: every Input
// combination yields a Decision; there is no path that allows without a
// verdict, and no internal failure that renders as exit 0.
func Translate(in Input) Decision {
	switch {
	case in.MalformedStdin != nil:
		return failClosed(receipts.CodeMalformedHookInput,
			fmt.Sprintf("malformed hook input: %v", in.MalformedStdin))

	case in.ExtractionFailed != nil:
		// §9 row two: a structured deny — fail-closed before the evaluator
		// is ever called (hook-spec rule), rendered as an exit-0 deny JSON
		// so Claude Code shows the reason.
		return Decision{
			ExitCode:    0,
			Permission:  hookspec.PermissionDeny,
			Reason:      fmt.Sprintf("principia could not classify this call and blocked it fail-closed (%v).", in.ExtractionFailed),
			ReceiptCode: receipts.CodeExtractionFailed,
		}

	case in.Shadow:
		// §9 row three: allowed, calmly labeled, zero network (FR-A6).
		return Decision{
			ExitCode:    0,
			Permission:  hookspec.PermissionAllow,
			Reason:      shadow.GuidanceShadow,
			ReceiptCode: receipts.CodeShadow,
		}

	case in.Panic != nil:
		return failClosed(receipts.CodeInternal,
			fmt.Sprintf("internal error: %v", in.Panic))

	case in.CallErr != nil:
		var q *QuotaError
		if errors.As(in.CallErr, &q) {
			// §9 row five, quota variant: calm block; buffered data
			// retained.
			return failClosed(receipts.CodeQuotaExceeded, q.Error())
		}
		// §9 row five: unreachable, timeout, non-200, garbage body —
		// evaluator_unavailable, fail-closed.
		return failClosed(receipts.CodeEvaluatorUnavail, in.CallErr.Error())

	case in.Response != nil:
		return translateVerdict(in.Response)

	default:
		// No verdict source reached the mapper: a pipeline bug. Fail
		// closed rather than guess.
		return failClosed(receipts.CodeInternal, "no verdict was produced (pipeline bug): blocked fail-closed")
	}
}

// translateVerdict maps a parsed 200 verdict:
//
//	allow (pass or not-applicable) → exit 0 allow        — pass is the only
//	                                                unconditional allow and
//	                                                fault-free not-applicable
//	                                                allows with it (D1: the
//	                                                outcome field rides into
//	                                                the receipt either way)
//	deny rule=no_policy_pinned     → exit 0 allow + guidance (decision D2)
//	deny (everything else)         → exit 0 deny JSON (rule + reason +
//	                                 corrective action)
func translateVerdict(resp *hookspec.EvaluateResponse) Decision {
	switch resp.Verdict {
	case hookspec.VerdictAllow:
		return Decision{
			ExitCode:    0,
			Permission:  hookspec.PermissionAllow,
			ReceiptCode: receipts.CodeOK,
		}
	case hookspec.VerdictDeny:
		if resp.Rule == hookspec.NoPolicyRule {
			// Decision D2 (ledger R2): the tenant-state deny is a
			// guidance allow — nothing is enforced before a pin exists,
			// and the alternative is per-call deny-noise.
			return Decision{
				ExitCode:    0,
				Permission:  hookspec.PermissionAllow,
				Reason:      shadow.GuidanceNoPolicy,
				ReceiptCode: receipts.CodeNotConfigured,
			}
		}
		return Decision{
			ExitCode:    0,
			Permission:  hookspec.PermissionDeny,
			Reason:      renderDeny(resp),
			ReceiptCode: receipts.CodePolicyViolation,
		}
	default:
		// ParseEvaluateResponse rejects unknown verdicts, so this is
		// unreachable from the client path; kept as fail-closed defense.
		return failClosed(receipts.CodeEvaluatorUnavail,
			fmt.Sprintf("unknown evaluator verdict %q", resp.Verdict))
	}
}

// renderDeny renders the denial Claude Code shows the agent: reason first,
// corrective action second — the field that makes a denial useful instead
// of fatal (hook-spec).
func renderDeny(resp *hookspec.EvaluateResponse) string {
	reason := resp.Reason
	if reason == "" {
		reason = fmt.Sprintf("blocked by rule %s", resp.Rule)
	}
	if resp.CorrectiveAction != "" {
		reason += " — " + resp.CorrectiveAction
	}
	return reason
}

func failClosed(code, detail string) Decision {
	return Decision{
		ExitCode:    2,
		Stderr:      fmt.Sprintf("principia: call blocked (%s): %s", code, detail),
		ReceiptCode: code,
	}
}
