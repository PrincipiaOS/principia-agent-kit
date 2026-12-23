// Package hookspec pins the two wire contracts `principia check` speaks
// (docs/cli-design.md §5): hook-spec v0.2 `POST /v1/evaluate` — this repo is
// the contract's first client — and the Claude Code PreToolUse hook
// envelope. All types are additive-only within v0.x: unknown fields are
// ignored on parse, never rejected.
package hookspec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Verdict values on the evaluate wire.
const (
	VerdictAllow = "allow"
	VerdictDeny  = "deny"
)

// Outcome values on allow responses — the additive coverage field (launch
// decision D1, ledger R1). A deny never carries one.
const (
	OutcomePass          = "pass"
	OutcomeNotApplicable = "not-applicable"
)

// NoPolicyRule is the evaluator's structured deny when the org has no
// pinned pack. The CLI renders it as a guidance ALLOW, never deny-noise
// (decision D2, ledger R2).
const NoPolicyRule = "no_policy_pinned"

// Identity is hook-spec v0.2 (the `account` → `organization` rename).
type Identity struct {
	Vendor       string         `json:"vendor"`
	Organization string         `json:"organization"`
	Agent        string         `json:"agent"`
	Session      string         `json:"session"`
	Claims       map[string]any `json:"claims,omitempty"`
}

// RequestMeta is the request half of the evaluate request.
type RequestMeta struct {
	Method   string `json:"method"`
	Host     string `json:"host"`
	Path     string `json:"path"`
	Query    string `json:"query,omitempty"`
	BodySHA  string `json:"body_sha256,omitempty"`
	BodySize int    `json:"body_size,omitempty"`
	Digest   string `json:"digest,omitempty"`
	Tool     string `json:"tool"`
}

// EvaluateRequest is the CLI → evaluator body (§5.1 verbatim shape).
type EvaluateRequest struct {
	Identity  Identity       `json:"identity"`
	Request   RequestMeta    `json:"request"`
	Arguments map[string]any `json:"arguments,omitempty"`
	// CallRef is the caller-minted id for ONE hook invocation, shared by
	// every evaluate send that invocation makes (pack-declared extraction's
	// needs-input retry). The decision ledger records one row per attempt
	// under the shared ref — the column was reserved for exactly this
	// (decision_records: "call_ref stays NULL until tier-2 gives the
	// contract a call id to dedupe on"). Optional: older evaluators ignore
	// it, and a mint failure omits it.
	CallRef string `json:"call_ref,omitempty"`
}

// EvaluateResponse is the evaluator → CLI verdict. `policy_version` /
// `policy_digest` are null on the no_policy_pinned denial; `outcome` is
// present on allow responses only (D1).
type EvaluateResponse struct {
	Verdict          string `json:"verdict"`
	Rule             string `json:"rule,omitempty"`
	Reason           string `json:"reason,omitempty"`
	CorrectiveAction string `json:"corrective_action,omitempty"`
	PolicyVersion    string `json:"policy_version,omitempty"`
	PolicyDigest     string `json:"policy_digest,omitempty"`
	Outcome          string `json:"outcome,omitempty"`
	// NeedsInput is the pack-declared extraction hook: on a deny whose rows
	// could not resolve because their bound argument paths were absent from
	// the shipped arguments, the evaluator lists those paths
	// (`arguments.<key>…`, dotted) from the PINNED policy — never from the
	// call. The CLI re-extracts them from the original tool input and sends
	// once more. Absent on every other verdict; older evaluators never set
	// it and older CLIs drop it (additive rule).
	NeedsInput []string `json:"needs_input,omitempty"`
}

// ParseEvaluateResponse decodes a 200 body. Unknown fields pass through
// (v0.x additive rule); an unknown `verdict` or undecodable body is a typed
// parse failure the caller renders fail-closed (hook-spec failure
// semantics: there is no fail-open mode anywhere).
func ParseEvaluateResponse(body []byte) (*EvaluateResponse, error) {
	var resp EvaluateResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("evaluator response is not valid JSON: %w", err)
	}
	switch resp.Verdict {
	case VerdictAllow, VerdictDeny:
	default:
		return nil, fmt.Errorf("unknown evaluator verdict %q", resp.Verdict)
	}
	switch resp.Outcome {
	case "", OutcomePass, OutcomeNotApplicable:
		// Known values: deny never carries one (normalized below).
	default:
		// Unknown outcome on an allow is an additive v0.x evolution
		// (e.g. a third value added server-side): tolerate and keep it
		// verbatim for the receipt — rejecting it would convert every
		// allow into a global evaluator_unavailable deny storm, the §13
		// worst case. Coverage treats it as decided.
		if resp.Verdict == VerdictDeny {
			resp.Outcome = ""
		}
	}
	if resp.Verdict == VerdictDeny {
		resp.Outcome = ""
	}
	return &resp, nil
}

// HookInput is the Claude Code → hook stdin schema (PreToolUse), pinned at
// build per delta 4. Parsed only by the check adapter (ledger R12).
type HookInput struct {
	SessionID     string         `json:"session_id"`
	ToolName      string         `json:"tool_name"`
	ToolInput     map[string]any `json:"tool_input"`
	ToolUseID     string         `json:"tool_use_id"`
	Cwd           string         `json:"cwd"`
	HookEventName string         `json:"hook_event_name"`
}

// ParseHookInput reads one hook JSON payload. Numbers decode as
// json.Number (not float64) so tool_input values stay token-exact through
// the evaluate request, the receipt arguments, and the chain hash — the
// canonical writer's json.Number discipline end to end; a float64 would
// be unusable there. Missing tool_name or an undecodable body is an error
// — the adapter renders it as the §9 malformed-hook-input row (exit 2,
// fail-closed).
func ParseHookInput(body []byte) (*HookInput, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var in HookInput
	if err := dec.Decode(&in); err != nil {
		return nil, fmt.Errorf("hook input is not valid JSON: %w", err)
	}
	// Decoder.Decode reads only the FIRST value; trailing data is a hook
	// contract violation exactly like undecodable input (Unmarshal would
	// have rejected it — keep that strictness).
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("hook input carries trailing data after the JSON object")
	}
	if strings.TrimSpace(in.ToolName) == "" {
		return nil, fmt.Errorf("hook input has no tool_name")
	}
	if in.ToolInput == nil {
		in.ToolInput = map[string]any{}
	}
	return &in, nil
}

// HookDecision is the permissionDecision value Claude Code acts on.
const (
	PermissionAllow = "allow"
	PermissionDeny  = "deny"
)

// HookOutput is the exit-0 decision envelope (§5.2). Exit 2 + stderr is the
// drift-proof floor under any envelope change (delta 4) — the envelope
// render lives here, alone, so an adaptation is one edit.
type HookOutput struct {
	HookSpecificOutput HookSpecificOutput `json:"hookSpecificOutput"`
}

// HookSpecificOutput is the inner envelope.
type HookSpecificOutput struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
}

// RenderHookOutput builds the exit-0 decision JSON.
func RenderHookOutput(permission, reason string) []byte {
	out := HookOutput{HookSpecificOutput: HookSpecificOutput{
		HookEventName:            "PreToolUse",
		PermissionDecision:       permission,
		PermissionDecisionReason: reason,
	}}
	b, err := json.Marshal(out)
	if err != nil {
		// Structs of strings cannot fail to marshal; unreachable.
		return []byte("{}")
	}
	return b
}
