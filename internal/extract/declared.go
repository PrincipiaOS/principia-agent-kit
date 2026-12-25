package extract

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Policy-set-declared extraction (backend docs/policy-set-declared-extraction.md):
// the pinned policy names the `arguments.<key>` paths its rows bind; the
// CLI resolves exactly those paths against the RAW tool input and ships the
// scalar values. The path list only ever comes from the evaluator
// (needs_input) or the local cache learned from it — never from the tool
// input or the host — so what crosses the privacy boundary stays "the
// scalars a human-approved policy declared", in any tool, with no per-tool
// extraction row.
const (
	// MaxDeclaredPaths bounds the list; a broken evaluator cannot turn one
	// response into unbounded work.
	MaxDeclaredPaths = 64
	// MaxDeclaredPathLength bounds one path in bytes. The authoring
	// contract allows 255 characters per parameterPath; UTF-8 runs to four
	// bytes per character, so the byte cap sits above the character bound
	// rather than silently rejecting conforming multibyte paths.
	MaxDeclaredPathLength = 1024
	declaredPathPrefix    = "arguments."
)

// DeclaredArguments resolves declared dotted `arguments.<key>` paths against
// the raw tool input and returns the scalar values as an Arguments-shaped
// map (nested paths build nested maps), the shape the evaluator's P4 walk
// reads back. A path the input does not carry is skipped — absent arguments
// are exactly what the evaluator renders unresolved-input. Only scalars
// (string, number, boolean) ship: a map or list at a declared path stays
// behind, matching the "exactly the scalars a policy declared" boundary.
// Numbers survive as json.Number verbatim, so digests stay token-exact.
//
// Malformed paths (wrong prefix, empty segment, over length, list over cap)
// reject the WHOLE list: the list is evaluator- or cache-sourced, so a
// malformed entry means a broken contract, not input to salvage.
func DeclaredArguments(input map[string]any, paths []string) (map[string]any, error) {
	if len(paths) > MaxDeclaredPaths {
		return nil, fmt.Errorf("declared path list carries %d paths (max %d)", len(paths), MaxDeclaredPaths)
	}
	out := make(map[string]any)
	for _, path := range paths {
		segments, err := declaredSegments(path)
		if err != nil {
			return nil, err
		}
		value, ok := walkPath(input, segments)
		if !ok || !isScalar(value) {
			continue
		}
		setPath(out, segments, value)
	}
	return out, nil
}

// ResolvesArgumentPath reports whether a dotted `arguments.<key>` path
// resolves in an Arguments-shaped map — the same walk the evaluator
// performs, used here to skip a needs-input retry when every declared path
// was already shipped.
func ResolvesArgumentPath(args map[string]any, path string) bool {
	segments, err := declaredSegments(path)
	if err != nil {
		return false
	}
	value, ok := walkPath(args, segments)
	return ok && value != nil
}

// MergeArguments deep-merges src into dst: map children merge, scalars and
// lists in src overwrite dst. Both sides are CLI-constructed from one
// pinned policy's declarations, so last-write-wins on scalars cannot carry
// adversarial structure.
func MergeArguments(dst, src map[string]any) {
	if dst == nil || src == nil {
		return
	}
	for key, value := range src {
		if srcMap, ok := value.(map[string]any); ok {
			if dstMap, ok := dst[key].(map[string]any); ok {
				MergeArguments(dstMap, srcMap)
				continue
			}
		}
		dst[key] = value
	}
}

// isScalar reports whether a tool-input value may cross the boundary:
// strings, booleans, and numbers (json.Number). Containers stay behind.
func isScalar(value any) bool {
	switch value.(type) {
	case string, bool, json.Number:
		return true
	default:
		return false
	}
}

// declaredSegments validates one declared path and splits it into key
// segments (the `arguments.` prefix stripped).
func declaredSegments(path string) ([]string, error) {
	if path == "" || len(path) > MaxDeclaredPathLength || !strings.HasPrefix(path, declaredPathPrefix) {
		return nil, fmt.Errorf("declared path %q is not an arguments.<key> path", path)
	}
	segments := strings.Split(strings.TrimPrefix(path, declaredPathPrefix), ".")
	for _, seg := range segments {
		if seg == "" {
			return nil, fmt.Errorf("declared path %q has an empty segment", path)
		}
	}
	return segments, nil
}

// walkPath follows segments through nested maps (the evaluator's P4 walk:
// a missing key or a non-map intermediate stops the walk).
func walkPath(from map[string]any, segments []string) (any, bool) {
	var value any = from
	for _, seg := range segments {
		m, isMap := value.(map[string]any)
		if !isMap {
			return nil, false
		}
		next, ok := m[seg]
		if !ok {
			return nil, false
		}
		value = next
	}
	return value, true
}

// setPath writes value at the dotted segments inside out, creating
// intermediate maps as needed.
func setPath(out map[string]any, segments []string, value any) {
	m := out
	for _, seg := range segments[:len(segments)-1] {
		next, exists := m[seg].(map[string]any)
		if !exists {
			next = map[string]any{}
			m[seg] = next
		}
		m = next
	}
	m[segments[len(segments)-1]] = value
}
