package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// The declared-path resolver must mirror the evaluator's P4 walk exactly:
// nested maps build nested Arguments, absent paths skip, json.Number
// survives verbatim (the digest is computed over what ships).
func TestDeclaredArgumentsResolvesPaths(t *testing.T) {
	input := map[string]any{
		"recipient": "blocked.recipient@example.com",
		"amount":    json.Number("5000"),
		"nested":    map[string]any{"path": map[string]any{"leaf": "v"}},
	}
	got, err := DeclaredArguments(input, []string{
		"arguments.recipient",
		"arguments.amount",
		"arguments.nested.path.leaf",
		"arguments.missing",
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got["recipient"] != "blocked.recipient@example.com" {
		t.Errorf("recipient: got %v", got["recipient"])
	}
	if num, ok := got["amount"].(json.Number); !ok || num != "5000" {
		t.Errorf("amount must stay a json.Number, got %T %v", got["amount"], got["amount"])
	}
	nested, ok := got["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested map lost: %v", got["nested"])
	}
	if inner, ok := nested["path"].(map[string]any); !ok || inner["leaf"] != "v" {
		t.Errorf("nested leaf lost: %v", nested)
	}
	if _, present := got["missing"]; present {
		t.Errorf("absent path must skip, got %v", got["missing"])
	}
}

// A nil value is the evaluator's "did not resolve" — the walk must skip it
// exactly like an absent key.
func TestDeclaredArgumentsSkipsNilValues(t *testing.T) {
	got, err := DeclaredArguments(map[string]any{"k": nil}, []string{"arguments.k"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("nil value must skip, got %v", got)
	}
}

// Only scalars cross the boundary: a map or list at a declared path stays
// behind, matching the "exactly the scalars a policy declared" contract.
func TestDeclaredArgumentsShipsScalarsOnly(t *testing.T) {
	input := map[string]any{
		"m": map[string]any{"deep": "v"},
		"l": []any{"a", "b"},
		"s": "keep",
	}
	got, err := DeclaredArguments(input, []string{"arguments.m", "arguments.l", "arguments.s"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if len(got) != 1 || got["s"] != "keep" {
		t.Errorf("containers must stay behind, got %v", got)
	}
}

func TestDeclaredArgumentsRejectsMalformedLists(t *testing.T) {
	cases := []struct {
		name  string
		paths []string
	}{
		{"wrong_prefix", []string{"response.body"}},
		{"bare_key", []string{"recipient"}},
		{"empty_segment", []string{"arguments.a..b"}},
		{"trailing_dot", []string{"arguments.a."}},
		{"empty_string", []string{""}},
		{"over_length", []string{"arguments." + strings.Repeat("x", MaxDeclaredPathLength)}},
	}
	for _, tc := range cases {
		if _, err := DeclaredArguments(map[string]any{"a": map[string]any{}}, tc.paths); err == nil {
			t.Errorf("%s: expected a wholesale rejection", tc.name)
		}
	}
	if _, err := DeclaredArguments(map[string]any{}, make([]string, MaxDeclaredPaths+1)); err == nil {
		t.Errorf("over-cap list must reject")
	}
}

func TestResolvesArgumentPath(t *testing.T) {
	args := map[string]any{"a": map[string]any{"b": json.Number("1")}}
	if !ResolvesArgumentPath(args, "arguments.a.b") {
		t.Errorf("nested path must resolve")
	}
	if !ResolvesArgumentPath(args, "arguments.a") {
		t.Errorf("map-valued path must resolve")
	}
	if ResolvesArgumentPath(args, "arguments.a.b.c") {
		t.Errorf("walking into a scalar must not resolve")
	}
	if ResolvesArgumentPath(args, "arguments.missing") {
		t.Errorf("absent path must not resolve")
	}
	if ResolvesArgumentPath(args, "not-a-declared-path") {
		t.Errorf("malformed path must not resolve")
	}
}

func TestMergeArgumentsDeepMerges(t *testing.T) {
	dst := map[string]any{"a": map[string]any{"keep": "x"}, "scalar": "old"}
	MergeArguments(dst, map[string]any{
		"a":      map[string]any{"add": "y"},
		"b":      map[string]any{"leaf": json.Number("2")},
		"scalar": "new",
	})
	a := dst["a"].(map[string]any)
	if a["keep"] != "x" || a["add"] != "y" {
		t.Errorf("deep merge lost siblings: %v", a)
	}
	if dst["scalar"] != "new" || dst["b"].(map[string]any)["leaf"] != json.Number("2") {
		t.Errorf("scalar overwrite / new branch lost: %v", dst)
	}
}

// Canonical-marshaling sanity: the merged arguments must digest the same
// way the canonical writer reads them (json.Number end to end).
func TestDeclaredArgumentsMarshalCanonically(t *testing.T) {
	input := map[string]any{"amount": json.Number("5000")}
	got, err := DeclaredArguments(input, []string{"arguments.amount"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Contains(data, []byte(`"amount":5000`)) {
		t.Errorf("json.Number must marshal token-exact, got %s", data)
	}
	if fmt.Sprintf("%T", got["amount"]) != "json.Number" {
		t.Errorf("type drifted: %T", got["amount"])
	}
}
