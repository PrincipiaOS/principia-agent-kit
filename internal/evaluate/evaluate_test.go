package evaluate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
	"github.com/PrincipiaOS/principia-agent-kit/internal/hookspec"
	"github.com/PrincipiaOS/principia-agent-kit/internal/receipts"
)

// G7 (mapping half) — every golden contract body maps through the ONE §9
// translation to its table row. The parse-failure bodies arrive here as
// ParseErrors (the client classifies them), so the cases drive both layers
// exactly as a live call would.
func TestContractCasesMapToNineRows(t *testing.T) {
	for _, tc := range hookspec.ContractCases() {
		tc := tc
		t.Run(tc.Name, func(t *testing.T) {
			in := evaluateInputForBody(tc.Body)
			d := Translate(in)
			assertRow(t, tc.Name, d, in)
		})
	}
}

// evaluateInputForBody runs the body through the client's parse path so
// the mapping sees the same typed failures production sees.
func evaluateInputForBody(body []byte) Input {
	resp, err := hookspec.ParseEvaluateResponse(body)
	if err != nil {
		return Input{CallErr: &ParseError{err}}
	}
	return Input{Response: resp}
}

func assertRow(t *testing.T, name string, d Decision, in Input) {
	t.Helper()
	switch {
	case strings.Contains(name, "allow_pass"):
		wantAllow(t, d, receipts.CodeOK)
	case strings.Contains(name, "allow_not_applicable"):
		wantAllow(t, d, receipts.CodeOK)
	case name == "allow_without_outcome":
		wantAllow(t, d, receipts.CodeOK)
	case strings.Contains(name, "no_policy_pinned"):
		// D2: guidance allow, never deny-noise.
		wantAllow(t, d, receipts.CodeNotConfigured)
		if !strings.Contains(d.Reason, "/principia:packs") {
			t.Errorf("guidance reason must carry the next step, got %q", d.Reason)
		}
	case strings.Contains(name, "deny_with_corrective") || strings.Contains(name, "deny_indeterminate"):
		wantDenyJSON(t, d, receipts.CodePolicyViolation)
		if !strings.Contains(d.Reason, "Retry with") {
			t.Errorf("deny reason must carry the corrective action, got %q", d.Reason)
		}
	case name == "deny_needs_input_declared_paths":
		wantDenyJSON(t, d, receipts.CodePolicyViolation)
	case strings.HasPrefix(name, "parse_error"):
		if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeEvaluatorUnavail {
			t.Fatalf("garbage/unknown verdict must fail closed as evaluator_unavailable, got exit %d code %s", d.ExitCode, d.ReceiptCode)
		}
		if d.Permission != "" || d.Reason != "" {
			t.Fatalf("exit-2 rows emit stderr only")
		}
	default:
		t.Fatalf("case %s not mapped to a §9 row", name)
	}
}

func wantAllow(t *testing.T, d Decision, code string) {
	t.Helper()
	if d.ExitCode != 0 || d.Permission != hookspec.PermissionAllow || d.ReceiptCode != code {
		t.Fatalf("got exit %d perm %q code %s", d.ExitCode, d.Permission, d.ReceiptCode)
	}
}

func wantDenyJSON(t *testing.T, d Decision, code string) {
	t.Helper()
	if d.ExitCode != 0 || d.Permission != hookspec.PermissionDeny || d.ReceiptCode != code {
		t.Fatalf("got exit %d perm %q code %s", d.ExitCode, d.Permission, d.ReceiptCode)
	}
}

// The rest of the §9 table, driven directly.
func TestTranslateMatrix(t *testing.T) {
	cases := []struct {
		name  string
		in    Input
		check func(t *testing.T, d Decision)
	}{
		{
			name: "malformed_stdin_exit2",
			in:   Input{MalformedStdin: fmt.Errorf("no tool_name")},
			check: func(t *testing.T, d Decision) {
				if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeMalformedHookInput {
					t.Fatalf("exit %d code %s", d.ExitCode, d.ReceiptCode)
				}
				if !strings.Contains(d.Stderr, "malformed_input") {
					t.Fatalf("stderr must name the code: %q", d.Stderr)
				}
			},
		},
		{
			name: "extraction_failure_deny_json",
			in:   Input{ExtractionFailed: fmt.Errorf("no file_path")},
			check: func(t *testing.T, d Decision) {
				wantDenyJSON(t, d, receipts.CodeExtractionFailed)
				if !strings.Contains(d.Reason, "fail-closed") {
					t.Fatalf("extraction deny must say fail-closed: %q", d.Reason)
				}
			},
		},
		{
			name: "shadow_allow_guidance",
			in:   Input{Shadow: true},
			check: func(t *testing.T, d Decision) {
				wantAllow(t, d, receipts.CodeShadow)
				if !strings.Contains(d.Reason, "shadow mode") || !strings.Contains(d.Reason, "/principia:packs") {
					t.Fatalf("shadow reason must label and guide: %q", d.Reason)
				}
			},
		},
		{
			name: "panic_exit2_internal",
			in:   Input{Panic: fmt.Errorf("index out of range")},
			check: func(t *testing.T, d Decision) {
				if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeInternal {
					t.Fatalf("exit %d code %s", d.ExitCode, d.ReceiptCode)
				}
			},
		},
		{
			name: "quota_429_exit2",
			in:   Input{CallErr: &QuotaError{Message: "monthly cap reached"}},
			check: func(t *testing.T, d Decision) {
				if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeQuotaExceeded {
					t.Fatalf("exit %d code %s", d.ExitCode, d.ReceiptCode)
				}
				if !strings.Contains(d.Stderr, "monthly cap reached") {
					t.Fatalf("quota stderr carries the server message: %q", d.Stderr)
				}
			},
		},
		{
			name: "transport_error_exit2",
			in:   Input{CallErr: &TransportError{errors.New("connection refused")}},
			check: func(t *testing.T, d Decision) {
				if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeEvaluatorUnavail {
					t.Fatalf("exit %d code %s", d.ExitCode, d.ReceiptCode)
				}
			},
		},
		{
			name: "status_500_exit2",
			in:   Input{CallErr: &StatusError{Status: 500}},
			check: func(t *testing.T, d Decision) {
				if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeEvaluatorUnavail {
					t.Fatalf("exit %d code %s", d.ExitCode, d.ReceiptCode)
				}
			},
		},
		{
			name: "no_verdict_source_is_internal",
			in:   Input{},
			check: func(t *testing.T, d Decision) {
				if d.ExitCode != 2 || d.ReceiptCode != receipts.CodeInternal {
					t.Fatalf("an empty pipeline state must fail closed internal, got exit %d code %s", d.ExitCode, d.ReceiptCode)
				}
			},
		},
		{
			name: "allow_is_quiet",
			in:   Input{Response: &hookspec.EvaluateResponse{Verdict: hookspec.VerdictAllow, Outcome: hookspec.OutcomePass}},
			check: func(t *testing.T, d Decision) {
				wantAllow(t, d, receipts.CodeOK)
				if d.Reason != "" {
					t.Fatalf("allows stay quiet, got %q", d.Reason)
				}
			},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t, Translate(tc.in))
		})
	}
}

// The live-client failure classes: quota, non-200, garbage, unknown
// verdict, timeout, unreachable — each lands on its §9 row through the
// client, not just the mapper.
func TestClientFailureClasses(t *testing.T) {
	build := func(handler http.HandlerFunc) (*Client, *hookspec.EvaluateRequest) {
		srv := httptest.NewServer(handler)
		t.Cleanup(srv.Close)
		return NewClient(srv.URL, "evt_test", Budgets{Connect: time.Second, Overall: 2 * time.Second}), sampleRequest()
	}

	req := sampleRequest()

	// Quota 429 → QuotaError → quota row.
	c, _ := build(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"code":"quota_exceeded","message":"monthly cap reached"}`))
	})
	_, err := c.Evaluate(context.Background(), req)
	var q *QuotaError
	if !errors.As(err, &q) || !strings.Contains(q.Error(), "monthly cap reached") {
		t.Fatalf("429 must classify as QuotaError with the structured message, got %v", err)
	}
	if got := Translate(Input{CallErr: err}); got.ReceiptCode != receipts.CodeQuotaExceeded || got.ExitCode != 2 {
		t.Fatalf("429 mapped to %+v", got)
	}

	// Auth bearer present.
	var sawAuth string
	c2, _ := build(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		w.Write([]byte(`{"verdict":"allow"}`))
	})
	if _, err := c2.Evaluate(context.Background(), req); err != nil {
		t.Fatalf("happy call: %v", err)
	}
	if sawAuth != "Bearer evt_test" {
		t.Fatalf("bearer missing: %q", sawAuth)
	}

	// Non-200 → StatusError → evaluator_unavailable.
	c3, _ := build(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	_, err = c3.Evaluate(context.Background(), req)
	var s *StatusError
	if !errors.As(err, &s) || s.Status != 500 {
		t.Fatalf("500 must classify as StatusError, got %v", err)
	}

	// Unknown verdict → ParseError → evaluator_unavailable.
	c4, _ := build(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"verdict":"maybe"}`))
	})
	_, err = c4.Evaluate(context.Background(), req)
	var p *ParseError
	if !errors.As(err, &p) {
		t.Fatalf("unknown verdict must classify as ParseError, got %v", err)
	}

	// Unreachable → TransportError.
	c5 := NewClient("http://127.0.0.1:1", "evt_test", Budgets{Connect: 200 * time.Millisecond, Overall: time.Second})
	_, err = c5.Evaluate(context.Background(), req)
	var tr *TransportError
	if !errors.As(err, &tr) {
		t.Fatalf("unreachable must classify as TransportError, got %v", err)
	}

	// The overall budget fires (a handler that hangs past it).
	c6, _ := build(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	})
	start := time.Now()
	_, err = c6.Evaluate(context.Background(), req)
	if !errors.As(err, &tr) {
		t.Fatalf("hang must surface as TransportError, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2500*time.Millisecond {
		t.Fatalf("overall budget did not fire promptly: %v", elapsed)
	}

	// Timeout maps to the evaluator_unavailable row.
	if got := Translate(Input{CallErr: err}); got.ReceiptCode != receipts.CodeEvaluatorUnavail {
		t.Fatalf("timeout mapped to %s", got.ReceiptCode)
	}
}

// The wire REQUEST matches hook-spec v0.2 + the CLI deltas (9/10).
func TestRequestShape(t *testing.T) {
	req := sampleRequest()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var probe struct {
		Identity struct {
			Vendor       string         `json:"vendor"`
			Organization string         `json:"organization"` // the v0.2 rename
			Agent        string         `json:"agent"`
			Session      string         `json:"session"`
			Claims       map[string]any `json:"claims"`
		} `json:"identity"`
		Request struct {
			Method string `json:"method"`
			Host   string `json:"host"`
			Path   string `json:"path"`
			Tool   string `json:"tool"`
			Digest string `json:"digest"`
		} `json:"request"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if probe.Identity.Vendor != "principia-cli" || probe.Identity.Agent != "claude-code" || probe.Identity.Session != "sess1" {
		t.Fatalf("identity per delta 9: %+v", probe.Identity)
	}
	if probe.Identity.Organization != "org_123" {
		t.Fatalf("organization must use the v0.2 name: %+v", probe.Identity)
	}
	if probe.Identity.Claims["business_unit_id"] != config.BusinessUnitID {
		t.Fatalf("business_unit_id per delta 10: %+v", probe.Identity.Claims)
	}
	if probe.Request.Method != "WRITE" || probe.Request.Host != "file" || probe.Request.Tool != "Write" || probe.Request.Digest == "" {
		t.Fatalf("request block: %+v", probe.Request)
	}
}

func sampleRequest() *hookspec.EvaluateRequest {
	return &hookspec.EvaluateRequest{
		Identity: hookspec.Identity{
			Vendor:       "principia-cli",
			Organization: "org_123",
			Agent:        "claude-code",
			Session:      "sess1",
			Claims:       map[string]any{"business_unit_id": "personal"},
		},
		Request: hookspec.RequestMeta{
			Method: "WRITE",
			Host:   "file",
			Path:   "/tmp/a.txt",
			Digest: "aa",
			Tool:   "Write",
		},
		Arguments: map[string]any{"path": "/tmp/a.txt"},
	}
}
