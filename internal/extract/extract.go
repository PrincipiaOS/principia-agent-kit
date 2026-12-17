// Package extract classifies a tool call into the hook-spec request shape
// (docs/cli-design.md §4.1 delta 5). It is a built-in per-tool table, not
// config: the Claude Code plugin flow has no mapping-pin mechanism. Domain
// types only — hook-stdin parsing lives in the check adapter (ledger R12).
//
// Extraction classifies arguments; it never decides policy — verdicts come
// from the evaluator. An extraction failure is fail-closed before the
// evaluator is called (hook-spec rule): the check adapter renders it as a
// structured `extraction_failed` deny.
package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/mgowtam/principia-agent-kit/internal/receipts"
)

// request.method constants per delta-5 row (ledger R4): the evaluate schema
// requires a non-empty string and the engine never matches on it — the
// golden tests pin them.
const (
	MethodWrite = "WRITE"
	MethodEdit  = "EDIT"
	MethodFetch = "FETCH"
	MethodExec  = "EXEC"
	MethodMCP   = "MCP"
)

// HostFile is the request.host sentinel for file tools (§5.1: the packs'
// path-guard bounds absolute file roots, not network hosts).
const HostFile = "file"

// Input is one tool call as the adapter saw it: the Claude Code tool name,
// its tool_input object, and the hook's cwd (used to resolve relative
// paths — ledger R14).
type Input struct {
	Tool  string
	Input map[string]any
	Cwd   string
}

// Extraction is the classified request: the evaluate request's `request`
// block plus the extracted arguments. Digest covers the extracted
// representation (§5.1: the CLI's canonical request digest for the receipt
// chain — no raw bodies, NFR-A4).
type Extraction struct {
	Tool      string
	Method    string
	Host      string
	Path      string
	Query     string
	Arguments map[string]any
}

// Digest computes the composite digest: SHA-256 over
// method \0 host \0 path \0 query \0 canonicalJSON(arguments), the same
// five-part shape as the exgress request digest, with the extracted
// arguments as the body-analogue — canonicalized WITHOUT the receipt hash
// domain (the receipt domain marks receipt-hash preimages; a request
// digest is a different type). All Bash calls share one digest by design —
// unclassified calls are the same request shape to the engine.
func (e *Extraction) Digest() (string, error) {
	args := e.Arguments
	if args == nil {
		args = map[string]any{}
	}
	canonical, err := receipts.CanonicalValueBytes(args)
	if err != nil {
		return "", fmt.Errorf("canonicalize arguments for digest: %w", err)
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", e.Method, e.Host, e.Path, e.Query)
	h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Error is an extraction failure for a known tool row: missing or unusable
// arguments. The check adapter renders it fail-closed (§9 row two).
type Error struct {
	Tool   string
	Detail string
}

func (e *Error) Error() string {
	return fmt.Sprintf("extraction failed for %s: %s", e.Tool, e.Detail)
}

// Extract applies the delta-5 table.
func Extract(in Input) (*Extraction, error) {
	tool := strings.TrimSpace(in.Tool)
	if tool == "" {
		return nil, &Error{Tool: in.Tool, Detail: "no tool name"}
	}
	switch {
	case tool == "Write":
		return fileTool(in, MethodWrite)
	case tool == "Edit":
		return fileTool(in, MethodEdit)
	case tool == "WebFetch":
		return webFetch(in)
	case tool == "Bash":
		// Unclassified in v0.1 (delta 5): free-form commands are not
		// parsed — the stated packs' coverage boundary, not a bug. Still
		// receipted, still evaluated (not-applicable → allow), visible in
		// coverage.
		return &Extraction{Tool: tool, Method: MethodExec, Arguments: map[string]any{}}, nil
	case strings.HasPrefix(tool, "mcp__"):
		// Full tool name passes through; tool_input verbatim (delta 5).
		// Per-server extraction arrives with `mcp serve` (M2).
		return &Extraction{Tool: tool, Method: MethodMCP, Arguments: copyArgs(in.Input)}, nil
	default:
		// No table row: fail closed rather than ship an unknown tool's
		// input or pretend the call is covered. Calm structured deny with
		// a next step (NFR-A6).
		return nil, &Error{Tool: tool, Detail: "no extraction rule — add the tool to the hook matcher and the extraction table"}
	}
}

func fileTool(in Input, method string) (*Extraction, error) {
	raw, ok := in.Input["file_path"]
	if !ok {
		return nil, &Error{Tool: in.Tool, Detail: "no file_path in tool_input"}
	}
	pathStr, ok := raw.(string)
	if !ok || strings.TrimSpace(pathStr) == "" {
		return nil, &Error{Tool: in.Tool, Detail: "file_path is not a non-empty string"}
	}
	abs, err := resolvePath(pathStr, in.Cwd)
	if err != nil {
		return nil, &Error{Tool: in.Tool, Detail: err.Error()}
	}
	return &Extraction{
		Tool:      in.Tool,
		Method:    method,
		Host:      HostFile,
		Path:      abs,
		Arguments: map[string]any{"path": abs},
	}, nil
}

// resolvePath resolves a tool-input path against the hook's cwd (R14:
// relative paths occur; packs bind absolute roots). Absolute paths pass
// through cleaned; a relative path with no cwd is an extraction failure —
// sending a root-relative guess would let it dodge every bound root.
func resolvePath(path, cwd string) (string, error) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	if strings.TrimSpace(cwd) == "" {
		return "", fmt.Errorf("relative path %q and hook carried no cwd to resolve against", path)
	}
	return filepath.Clean(filepath.Join(cwd, path)), nil
}

func webFetch(in Input) (*Extraction, error) {
	raw, ok := in.Input["url"]
	if !ok {
		return nil, &Error{Tool: in.Tool, Detail: "no url in tool_input"}
	}
	urlStr, ok := raw.(string)
	if !ok || strings.TrimSpace(urlStr) == "" {
		return nil, &Error{Tool: in.Tool, Detail: "url is not a non-empty string"}
	}
	u, err := url.Parse(urlStr)
	if err != nil {
		// The Detail reaches the deny JSON, the receipt, and a later
		// consented sync — redact credentials-bearing input exactly like
		// the extracted arguments (delta 11 applies to error text too).
		return nil, &Error{Tool: in.Tool, Detail: fmt.Sprintf("url does not parse: %v", redactUserinfo(err))}
	}
	if u.Host == "" {
		clean := *u
		clean.User = nil
		return nil, &Error{Tool: in.Tool, Detail: fmt.Sprintf("url %q has no host", clean.String())}
	}
	// Credential-bearing URLs (https://token@api.example.com/…) are a real
	// WebFetch pattern: userinfo is stripped before the url enters the
	// evaluate request, the receipt, and any later consented sync (the
	// payload boundary is extracted arguments — never ship a secret that
	// happened to be in the input; §14 as-built note 11).
	extractedURL := urlStr
	if u.User != nil {
		clean := *u
		clean.User = nil
		extractedURL = clean.String()
	}
	return &Extraction{
		Tool:      in.Tool,
		Method:    MethodFetch,
		Host:      u.Host,
		Path:      u.EscapedPath(),
		Query:     u.RawQuery,
		Arguments: map[string]any{"url": extractedURL, "host": u.Host},
	}, nil
}

func copyArgs(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// redactUserinfo scrubs credential-bearing URL text from parse-error
// messages: url.Parse errors quote the input, and the Detail flows into
// the deny JSON, the receipt, and a later consented sync — the same
// boundary delta 11 protects. The first '@' ends the userinfo (URLs
// percent-encode literal '@' in credentials).
func redactUserinfo(err error) string {
	s := err.Error()
	at := strings.Index(s, "@")
	if at == -1 {
		return s
	}
	start := 0
	if i := strings.LastIndex(s[:at], "://"); i != -1 {
		start = i + 3
	}
	return s[:start] + "[redacted]@" + s[at+1:]
}
