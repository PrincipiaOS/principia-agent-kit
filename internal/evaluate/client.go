// Package evaluate is the /v1/evaluate client (hook-spec v0.2, evt_ bearer)
// and the home of the ONE verdict→exit translation function (§9, ledger
// R11): the §9 table is this file's spec; cli-design.md's §6.3 steps and
// §11's golden cases derive from it — never edit a doc location alone.
//
// Failure semantics are the hook-spec's: transport error, timeout, non-200,
// garbage body, unknown verdict → fail-closed. There is no fail-open mode
// anywhere.
package evaluate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
	"github.com/PrincipiaOS/principia-agent-kit/internal/hookspec"
)

// maxResponseBody caps evaluate responses. Verdicts are small; a runaway
// server must not read as a hang.
const maxResponseBody = 1 << 20

// Budgets are the per-call client budgets (delta 6): connect 2 s, overall
// 5 s, config-adjustable — strictly under the ~10 s hook timeout so
// ordinary failures exit 2 well before the runtime kill (the R6 residual
// is process-level pathology only).
type Budgets struct {
	Connect time.Duration
	Overall time.Duration
}

func (b Budgets) withDefaults() Budgets {
	if b.Connect <= 0 {
		b.Connect = time.Duration(config.DefaultConnectTimeoutMS) * time.Millisecond
	}
	if b.Overall <= 0 {
		b.Overall = time.Duration(config.DefaultOverallTimeoutMS) * time.Millisecond
	}
	return b
}

// Client calls the evaluator.
type Client struct {
	base    string
	token   string
	budgets Budgets
	http    *http.Client
}

// NewClient builds the evaluate client. The token is the evt_ evaluator
// credential; it is never logged and never rendered (§10).
func NewClient(baseURL, token string, budgets Budgets) *Client {
	budgets = budgets.withDefaults()
	transport := &http.Transport{
		DialContext: (&net.Dialer{Timeout: budgets.Connect}).DialContext,
	}
	return &Client{
		base:    strings.TrimRight(baseURL, "/"),
		token:   token,
		budgets: budgets,
		http: &http.Client{
			Transport: transport,
		},
	}
}

// Typed failures. Every one renders fail-closed; only the receipt code and
// the stderr wording differ.
type TransportError struct{ Err error }

func (e *TransportError) Error() string {
	return fmt.Sprintf("evaluator unreachable: %v", e.Err)
}
func (e *TransportError) Unwrap() error { return e.Err }

// QuotaError is the structured 429 (launch plan §4.5): a calm block, not a
// service fault. Buffered receipts are retained and retried later.
type QuotaError struct {
	Message string
}

func (e *QuotaError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("quota exceeded: %s", e.Message)
	}
	return "quota exceeded"
}

type StatusError struct {
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("evaluator returned HTTP %d", e.Status)
}

type ParseError struct{ Err error }

func (e *ParseError) Error() string {
	return fmt.Sprintf("evaluator response unusable: %v", e.Err)
}
func (e *ParseError) Unwrap() error { return e.Err }

// Evaluate posts one evaluate request with the overall-budget deadline.
func (c *Client) Evaluate(ctx context.Context, req *hookspec.EvaluateRequest) (*hookspec.EvaluateResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, &TransportError{fmt.Errorf("encode evaluate request: %w", err)}
	}
	budgets := c.budgets
	ctx, cancel := applyBudget(ctx, budgets.Overall)
	defer cancel()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/evaluate", bytes.NewReader(body))
	if err != nil {
		return nil, &TransportError{err}
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, &TransportError{err}
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody))
	if err != nil {
		return nil, &TransportError{fmt.Errorf("read evaluate response: %w", err)}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, &QuotaError{Message: quotaMessage(data)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Status: resp.StatusCode, Body: truncate(string(data), 200)}
	}
	parsed, err := hookspec.ParseEvaluateResponse(data)
	if err != nil {
		return nil, &ParseError{err}
	}
	return parsed, nil
}

// applyBudget applies the overall budget unless the caller's own deadline
// is already tighter (a hook runtime kill approaching must win).
func applyBudget(ctx context.Context, overall time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < overall {
			return context.WithCancel(ctx)
		}
	}
	return context.WithTimeout(ctx, overall)
}

// quotaMessage extracts the structured body's message when one is present.
func quotaMessage(body []byte) string {
	var structured struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(body, &structured); err == nil {
		if structured.Message != "" {
			return structured.Message
		}
		if structured.Detail != "" {
			return structured.Detail
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// IsQuota reports whether err is the structured 429.
func IsQuota(err error) bool {
	var q *QuotaError
	return errors.As(err, &q)
}
