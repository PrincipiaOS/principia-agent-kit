package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
	"github.com/PrincipiaOS/principia-agent-kit/internal/declared"
	"github.com/PrincipiaOS/principia-agent-kit/internal/hookspec"
)

// Policy-set-declared extraction, end to end (principia-backend
// docs/policy-set-declared-extraction.md): an unrowed OpenClaw tool ships
// no arguments; the evaluator's unresolved-input deny names the bound
// paths; the CLI re-extracts them from the raw tool input and sends once
// more; the learned paths persist under the pin's digest and business unit
// so the next call is a single send. One receipt per invocation, one
// call_ref across the sends, one deadline across both.

// sendLog records the call_ref of every evaluate request the test server
// received, safe for the concurrent handler goroutines httptest spawns
// (a two-send test means two handler goroutines).
type sendLog struct {
	mu   sync.Mutex
	refs []string
}

func (l *sendLog) add(ref string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refs = append(l.refs, ref)
}

func (l *sendLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.refs)
}

func (l *sendLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.refs...)
}

// decode an evaluate request body inside a test server handler.
func decodeRequest(t *testing.T, r *http.Request) hookspec.EvaluateRequest {
	t.Helper()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request: %v", err)
	}
	var req hookspec.EvaluateRequest
	if err := json.Unmarshal(body, &req); err != nil {
		t.Errorf("request is not an evaluate request: %v", err)
	}
	return req
}

func TestDeclaredRetryShipsLearnedPathsThenCaches(t *testing.T) {
	h := newHarness(t)
	var log sendLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := decodeRequest(t, r)
		log.add(req.CallRef)
		if log.count() == 1 {
			if len(req.Arguments) != 0 {
				t.Errorf("cold cache: first send must ship no declared arguments, got %v", req.Arguments)
			}
			w.Write([]byte(`{"verdict":"deny","rule":"unresolved-input","reason":"unresolved-input: the call could not be resolved against the policy","needs_input":["arguments.recipient"],"policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
			return
		}
		if req.Arguments["recipient"] != "blocked.recipient@example.com" {
			t.Errorf("retry must ship the declared path, got %v", req.Arguments)
		}
		w.Write([]byte(`{"verdict":"deny","rule":"lev-email-guard","reason":"blocked recipient","policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"recipient": "blocked.recipient@example.com"})
	exit, stdout, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d, stdout: %s", exit, stdout)
	}
	dec := decodeDecision(t, stdout)
	if dec.HookSpecificOutput.PermissionDecision != hookspec.PermissionDeny {
		t.Fatalf("final decision %q, want deny", dec.HookSpecificOutput.PermissionDecision)
	}
	refs := log.snapshot()
	if len(refs) != 2 {
		t.Fatalf("sends %d, want the needs-input retry pair", len(refs))
	}
	if refs[0] == "" || refs[0] != refs[1] {
		t.Fatalf("call_ref must be minted once and shared by both sends: %v", refs)
	}

	// Exactly one receipt — the FINAL verdict, the FINAL digest, and the
	// shipped arguments.
	rec := h.lastReceipt()
	if rec == nil || rec.Rule != "lev-email-guard" || rec.PolicyDigest != "sha256:declared" {
		t.Fatalf("one final decision receipt expected, got %+v", rec)
	}
	if rec.Arguments["recipient"] != "blocked.recipient@example.com" {
		t.Errorf("receipt must record the shipped arguments, got %v", rec.Arguments)
	}

	// The cache holds the declaration under the pin's digest and unit.
	idx := declared.Load(h.dir)
	if idx.PolicyDigest != "sha256:declared" || idx.BusinessUnitID != config.BusinessUnitID {
		t.Fatalf("cache key: %+v", idx)
	}
	if got := idx.PathsFor(config.BusinessUnitID, "message"); len(got) != 1 || got[0] != "arguments.recipient" {
		t.Errorf("cache tool declaration: %v", got)
	}
}

// A transport failure on the retry falls back to send #1: the recorded
// verdict is the unresolved-input deny, and the recorded digest is send #1's
// — never the retry's widened argument set.
func TestDeclaredRetryTransportFailureFallsBackToSendOne(t *testing.T) {
	h := newHarness(t)
	var log sendLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decodeRequest(t, r)
		log.add("")
		if log.count() == 1 {
			w.Write([]byte(`{"verdict":"deny","rule":"unresolved-input","reason":"unresolved-input: the call could not be resolved against the policy","needs_input":["arguments.recipient"],"policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"recipient": "blocked.recipient@example.com"})
	exit, stdout, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d, stdout: %s", exit, stdout)
	}
	dec := decodeDecision(t, stdout)
	if dec.HookSpecificOutput.PermissionDecision != hookspec.PermissionDeny {
		t.Fatalf("decision %q, want the send-#1 deny", dec.HookSpecificOutput.PermissionDecision)
	}
	if log.count() != 2 {
		t.Fatalf("sends %d, want the failed retry attempt", log.count())
	}
	rec := h.lastReceipt()
	if rec == nil || rec.Rule != "unresolved-input" || rec.PolicyDigest != "sha256:declared" {
		t.Fatalf("send-#1 deny must survive, got %+v", rec)
	}
	if len(rec.Arguments) != 0 {
		t.Errorf("the receipt must pair send #1's digest with send #1's arguments, got %v", rec.Arguments)
	}
}

// Steady state: the cache pre-ships the declared paths, so the whole check
// is one evaluate round trip.
func TestDeclaredPreShipSingleSend(t *testing.T) {
	h := newHarness(t)
	idx := declared.Index{PolicyDigest: "sha256:declared", BusinessUnitID: config.BusinessUnitID, Tools: map[string][]string{
		"message": {"arguments.recipient"},
	}}
	if err := idx.Save(h.dir); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		req := decodeRequest(t, r)
		if req.Arguments["recipient"] != "blocked.recipient@example.com" {
			t.Errorf("pre-ship must carry the declared path, got %v", req.Arguments)
		}
		w.Write([]byte(`{"verdict":"deny","rule":"lev-email-guard","reason":"blocked recipient","policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"recipient": "blocked.recipient@example.com"})
	exit, _, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d", exit)
	}
	if posts != 1 {
		t.Fatalf("sends %d, want a single pre-shipped send", posts)
	}
}

// The retry fires only when the raw tool input can actually supply a path
// the first send lacked; a path absent from the input is the honest final
// unresolved-input deny — but the declaration still caches, because a
// future call may carry the value.
func TestDeclaredRetrySkippedWhenInputLacksPath(t *testing.T) {
	h := newHarness(t)
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		w.Write([]byte(`{"verdict":"deny","rule":"unresolved-input","reason":"unresolved-input: the call could not be resolved against the policy","needs_input":["arguments.absent"],"policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"recipient": "blocked.recipient@example.com"})
	exit, _, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d", exit)
	}
	if posts != 1 {
		t.Fatalf("sends %d, want no retry when the input lacks the path", posts)
	}
	rec := h.lastReceipt()
	if rec == nil || rec.Rule != "unresolved-input" {
		t.Fatalf("unresolved-input deny must be final, got %+v", rec)
	}
	idx := declared.Load(h.dir)
	if got := idx.PathsFor(config.BusinessUnitID, "message"); len(got) != 1 || got[0] != "arguments.absent" {
		t.Errorf("declaration must cache even when unresolvable, got %v", got)
	}
}

// An over-cap needs_input list cannot trigger the retry or ship anything —
// the CLI rejects the list wholesale.
func TestDeclaredOverCapListShipsNothing(t *testing.T) {
	h := newHarness(t)
	posts := 0
	paths := make([]string, 0, 65)
	for i := 0; i < 65; i++ {
		paths = append(paths, fmt.Sprintf("arguments.key_%02d", i))
	}
	list, _ := json.Marshal(paths)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		req := decodeRequest(t, r)
		if len(req.Arguments) != 0 {
			t.Errorf("an over-cap list must ship nothing, got %v", req.Arguments)
		}
		w.Write([]byte(fmt.Sprintf(`{"verdict":"deny","rule":"unresolved-input","reason":"unresolved-input: the call could not be resolved against the policy","needs_input":%s,"policy_digest":"sha256:declared"}`, list)))
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"key_00": "v"})
	exit, _, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d", exit)
	}
	if posts != 1 {
		t.Fatalf("sends %d, want no retry against an over-cap list", posts)
	}
	if idx := declared.Load(h.dir); len(idx.Tools) != 0 {
		t.Errorf("an over-cap list must not be cached, got %+v", idx)
	}
}

// A re-pin resets the cache: stale paths may pre-ship harmlessly (the
// evaluator ignores what no row binds), and the new pin re-teaches.
func TestDeclaredCacheResetsOnRepin(t *testing.T) {
	h := newHarness(t)
	idx := declared.Index{PolicyDigest: "sha256:old", BusinessUnitID: config.BusinessUnitID, Tools: map[string][]string{
		"message": {"arguments.recipient"},
	}}
	if err := idx.Save(h.dir); err != nil {
		t.Fatalf("seed cache: %v", err)
	}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		req := decodeRequest(t, r)
		if req.Arguments["recipient"] != "blocked.recipient@example.com" {
			t.Errorf("stale pre-ship is allowed, got %v", req.Arguments)
		}
		w.Write([]byte(`{"verdict":"allow","outcome":"not-applicable","policy_version":"email-guard-v2","policy_digest":"sha256:new"}`))
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"recipient": "blocked.recipient@example.com"})
	exit, stdout, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d: %s", exit, stdout)
	}
	dec := decodeDecision(t, stdout)
	if dec.HookSpecificOutput.PermissionDecision != hookspec.PermissionAllow {
		t.Fatalf("decision %q, want allow", dec.HookSpecificOutput.PermissionDecision)
	}
	if posts != 1 {
		t.Fatalf("sends %d, want a single send", posts)
	}
	got := declared.Load(h.dir)
	if got.PolicyDigest != "sha256:new" || len(got.Tools) != 0 {
		t.Fatalf("re-pin must reset the cache to the new digest: %+v", got)
	}
}

// The two sends of one invocation share the invocation's overall deadline:
// the retry inherits the remaining budget instead of a fresh one. The
// timings discriminate the regimes — a fresh per-send budget (500ms) would
// complete the 400ms retry, while the shared 500ms budget leaves ~200ms and
// the retry must fail back to send #1's verdict.
func TestDeclaredRetrySharesTheOverallDeadline(t *testing.T) {
	h := newHarness(t)
	var log sendLog
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decodeRequest(t, r)
		log.add("")
		if log.count() == 1 {
			time.Sleep(300 * time.Millisecond)
			w.Write([]byte(`{"verdict":"deny","rule":"unresolved-input","reason":"unresolved-input: the call could not be resolved against the policy","needs_input":["arguments.recipient"],"policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
			return
		}
		time.Sleep(400 * time.Millisecond)
		w.Write([]byte(`{"verdict":"deny","rule":"lev-email-guard","reason":"blocked recipient","policy_version":"email-guard-v1","policy_digest":"sha256:declared"}`))
	}))
	t.Cleanup(srv.Close)
	h.cfg.EvaluatorBaseURL = srv.URL
	h.cfg.OverallTimeoutMS = 500
	h.cfg.Save()
	t.Setenv(config.EnvEvaluatorToken, "evt_test")

	stdin := h.hookStdin("message", map[string]any{"recipient": "blocked.recipient@example.com"})
	exit, stdout, _ := h.runArgs([]string{"--agent", "openclaw"}, stdin)
	if exit != 0 {
		t.Fatalf("exit %d, stdout: %s", exit, stdout)
	}
	if log.count() != 2 {
		t.Fatalf("sends %d, want both attempts attempted", log.count())
	}
	rec := h.lastReceipt()
	if rec == nil || rec.Rule != "unresolved-input" {
		t.Fatalf("the retry must inherit the remaining budget and fall back, got %+v", rec)
	}
}
