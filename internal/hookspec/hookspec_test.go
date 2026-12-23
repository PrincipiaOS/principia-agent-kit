package hookspec

import (
	"strings"
	"testing"
)

// G7 (wire half) — the golden contract cases parse, and the D1 outcome
// field is asserted on every allow shape: `pass`, `not-applicable`,
// tolerated-absent (pre-D1 server), and always absent on denies.
func TestContractCasesParse(t *testing.T) {
	for _, tc := range ContractCases() {
		tc := tc
		t.Run(tc.Name, func(t *testing.T) {
			resp, err := ParseEvaluateResponse(tc.Body)
			if tc.WantParseErr {
				if err == nil {
					t.Fatalf("expected a parse failure for %s, got verdict %q", tc.Name, resp.Verdict)
				}
				return
			}
			if err != nil {
				t.Fatalf("parse %s: %v", tc.Name, err)
			}
			if resp.Verdict != tc.WantVerdict {
				t.Errorf("verdict %q, want %q", resp.Verdict, tc.WantVerdict)
			}
			if resp.Outcome != tc.WantOutcome {
				t.Errorf("outcome %q, want %q (decision D1)", resp.Outcome, tc.WantOutcome)
			}
			if resp.Rule != tc.WantRule {
				t.Errorf("rule %q, want %q", resp.Rule, tc.WantRule)
			}
			if len(resp.NeedsInput) != len(tc.WantNeedsInput) {
				t.Errorf("needs_input %v, want %v", resp.NeedsInput, tc.WantNeedsInput)
			}
			for i, path := range tc.WantNeedsInput {
				if i < len(resp.NeedsInput) && resp.NeedsInput[i] != path {
					t.Errorf("needs_input[%d] %q, want %q", i, resp.NeedsInput[i], path)
				}
			}
		})
	}
}

// D1 on the deny side: a deny never carries an outcome — the schema keeps
// them distinguishable.
func TestDenyNeverCarriesOutcome(t *testing.T) {
	resp, err := ParseEvaluateResponse([]byte(`{"verdict":"deny","rule":"r","outcome":"pass"}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Outcome != "" {
		t.Fatalf("deny with outcome %q parsed — denies must be decided-only", resp.Outcome)
	}
}

// Additive-field tolerance: unknown fields pass through (v0.x rule).
func TestUnknownFieldsTolerated(t *testing.T) {
	body := `{"verdict":"allow","policy_version":"v1","some_future_field":{"nested":true},"another":3}`
	resp, err := ParseEvaluateResponse([]byte(body))
	if err != nil {
		t.Fatalf("additive field rejected: %v", err)
	}
	if resp.Verdict != VerdictAllow || resp.PolicyVersion != "v1" {
		t.Fatalf("unexpected decode: %+v", resp)
	}
}

// The hook-stdin adapter rejects the failure modes the §9 malformed-input
// row covers.
func TestParseHookInputFailures(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"garbage", `not json`},
		{"array", `[1,2,3]`},
		{"trailing_data", `{"tool_name":"Bash"} trailing garbage`},
		{"trailing_object", `{"tool_name":"Bash"} {"tool_name":"Edit"}`},
		{"no_tool_name", `{"session_id":"s","tool_input":{}}`},
		{"empty_tool_name", `{"tool_name":"   "}`},
	}
	for _, tc := range cases {
		if _, err := ParseHookInput([]byte(tc.body)); err == nil {
			t.Errorf("%s: expected a parse failure", tc.name)
		}
	}
	in, err := ParseHookInput([]byte(`{"session_id":"s1","tool_name":"Write","tool_input":{"file_path":"/x"},"cwd":"/w","hook_event_name":"PreToolUse","tool_use_id":"u1","extra":"ignored"}`))
	if err != nil {
		t.Fatalf("valid hook input rejected: %v", err)
	}
	if in.ToolName != "Write" || in.SessionID != "s1" || in.Cwd != "/w" {
		t.Fatalf("decode mismatch: %+v", in)
	}
	if in.ToolInput["file_path"] != "/x" {
		t.Fatalf("tool_input lost: %+v", in.ToolInput)
	}
	if !strings.Contains(string(RenderHookOutput(PermissionAllow, "why")), `"permissionDecision":"allow"`) {
		t.Fatalf("envelope render wrong")
	}
}
