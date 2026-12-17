// Canonical receipt hashing — a byte-identical copy of exgress
// internal/receipts/canonical.go (cli-design.md §7, decision D3): the
// `exgress.receipt.v1` domain prefix, sorted-key canonical JSON,
// json.Number token preservation, duplicate-key rejection, and `hash`-field
// exclusion are pinned by the shared golden vectors
// (testdata/hash_vectors.json, generated in exgress 2026-12-17, task T4).
//
// Drift rule: any change to this file's behavior regenerates the vectors in
// EXGRESS first (exgress: `go test ./internal/receipts -run
// TestGoldenHashVectors -update`) and re-copies them here — never the
// reverse, never from this side. Deltas from the upstream file are limited
// to what M1 does not have: no Ed25519 batch-signing payload (delta 2) and
// one additive export (CanonicalBytes) used for the CLI's request digest.
package receipts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// recordHashDomain is part of the byte-identity contract with exgress —
// the shared vectors pin it; do not rename.
const recordHashDomain = "exgress.receipt.v1\n"

// GenesisHash is the prev_hash sentinel for seq 1 of a receipt chain.
const GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// CanonicalBytes renders a JSON object as the domain-prefixed canonical
// bytes the receipt hasher consumes (sorted keys, json.Number token
// preservation).
func CanonicalBytes(obj map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString(recordHashDomain)
	if err := writeCanonicalValue(&buf, obj); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CanonicalValueBytes renders a JSON object as canonical bytes WITHOUT the
// receipt hash domain — for digests of non-receipt data. Injecting
// `exgress.receipt.v1` into a request digest's preimage would be exactly
// the cross-type confusion the domain string exists to prevent; the CLI's
// composite request digest (internal/extract) uses this form.
func CanonicalValueBytes(obj map[string]any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonicalValue(&buf, obj); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// hashRecordJSON computes the canonical SHA-256 hex digest of a receipt JSON
// object, excluding the "hash" field itself. It parses strictly (rejecting
// duplicate object keys and trailing bytes) and preserves numeric tokens via
// json.Number so writer and verifier always hash identical canonical bytes,
// including any future additive fields.
func hashRecordJSON(raw []byte) (string, error) {
	obj, err := decodeStrictObject(raw)
	if err != nil {
		return "", err
	}
	return hashCanonicalObject(obj)
}

func hashCanonicalObject(obj map[string]any) (string, error) {
	// Copy top-level map without "hash" so callers' map stays intact.
	withoutHash := make(map[string]any, len(obj))
	for k, v := range obj {
		if k == "hash" {
			continue
		}
		withoutHash[k] = v
	}
	var buf bytes.Buffer
	buf.WriteString(recordHashDomain)
	if err := writeCanonicalValue(&buf, withoutHash); err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

// decodeStrictObject parses a single JSON object, rejecting duplicate keys at
// any nesting depth and rejecting trailing non-whitespace tokens.
func decodeStrictObject(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := decodeStrictValue(dec)
	if err != nil {
		return nil, err
	}
	// Reject any trailing token after the top-level object.
	if tok, err := dec.Token(); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("trailing bytes after JSON object: %w", err)
		}
		return nil, fmt.Errorf("unexpected trailing JSON token %v", tok)
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON object")
	}
	return obj, nil
}

func decodeStrictValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return tok, nil
	}
	switch delim {
	case '{':
		m := make(map[string]any)
		for dec.More() {
			kTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := kTok.(string)
			if !ok {
				return nil, fmt.Errorf("expected object key string, got %T", kTok)
			}
			if _, exists := m[key]; exists {
				return nil, fmt.Errorf("duplicate JSON key %q", key)
			}
			v, err := decodeStrictValue(dec)
			if err != nil {
				return nil, err
			}
			m[key] = v
		}
		end, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if end != json.Delim('}') {
			return nil, fmt.Errorf("expected '}', got %v", end)
		}
		return m, nil
	case '[':
		var arr []any
		for dec.More() {
			v, err := decodeStrictValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		end, err := dec.Token()
		if err != nil {
			return nil, err
		}
		if end != json.Delim(']') {
			return nil, fmt.Errorf("expected ']', got %v", end)
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func writeCanonicalValue(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		buf.Write(b)
	case json.Number:
		s := x.String()
		if !json.Valid([]byte(s)) {
			return fmt.Errorf("invalid JSON number %q", s)
		}
		buf.WriteString(s)
	case []any:
		buf.WriteByte('[')
		for i, item := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalValue(buf, x[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("unsupported canonical JSON value type %T", v)
	}
	return nil
}
