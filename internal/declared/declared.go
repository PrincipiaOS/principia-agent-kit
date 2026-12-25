// Package declared is the CLI's local index of policy-set-declared
// argument paths: per pinned-policy digest and business unit, which
// `arguments.<key>` paths the policy binds per tool. The evaluator teaches
// the index (needs_input on an unresolved-input deny, backend
// docs/policy-set-declared-extraction.md); later calls pre-ship the learned
// paths so the steady state is one evaluate round trip instead of two.
//
// The index is cache, never truth: any load failure yields the empty index
// and the learn path recovers it, so nothing here can gate, delay, or flip
// a verdict. It lives next to receipts.jsonl under the same data dir,
// holds no argument VALUES — only the path names a human-approved policy
// already declares — and is written 0600.
package declared

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// FileName is the index file under the data dir.
const FileName = "declared-paths.json"

// maxLoadBytes bounds the read: the index is small by construction, and a
// corrupt or hostile file must not degrade every call against the caller's
// deadline.
const maxLoadBytes = 64 << 10

// Index is the digest-and-unit-keyed declaration cache. One entry at a
// time: a re-pin or a business-unit change resets the tool map, and each
// tool re-learns once under the new key (one extra evaluate round trip).
type Index struct {
	PolicyDigest   string              `json:"policy_digest"`
	BusinessUnitID string              `json:"business_unit_id"`
	Tools          map[string][]string `json:"tools"`
}

// Path is the index file's location under the data dir.
func Path(dataDir string) string {
	return filepath.Join(dataDir, FileName)
}

// Load reads the index. ANY failure — missing, corrupt, oversized,
// unreadable — yields a usable empty index; a cache must never block the
// call.
func Load(dataDir string) Index {
	idx := Index{Tools: map[string][]string{}}
	if dataDir == "" {
		return idx
	}
	file, err := os.Open(Path(dataDir))
	if err != nil {
		return idx
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxLoadBytes+1))
	if err != nil || len(data) > maxLoadBytes || json.Unmarshal(data, &idx) != nil {
		return Index{Tools: map[string][]string{}}
	}
	if idx.Tools == nil {
		idx.Tools = map[string][]string{}
	}
	return idx
}

// PathsFor returns the learned declared paths for one tool, only when the
// index was taught under the same business unit (nil otherwise).
func (i Index) PathsFor(businessUnitID, tool string) []string {
	if i.BusinessUnitID != businessUnitID {
		return nil
	}
	return i.Tools[tool]
}

// Observe folds one evaluate response's teaching into the index: a digest
// or business-unit change resets the tool map (stale entries are harmless
// if pre-shipped, but never cleaned up otherwise), then a non-empty
// needs_input list becomes the tool's declaration under that key. Returns
// whether anything changed, so the caller skips no-op saves on the hot
// path.
func (i *Index) Observe(digest, businessUnitID, tool string, paths []string) bool {
	if digest == "" {
		return false
	}
	changed := false
	if i.PolicyDigest != digest || i.BusinessUnitID != businessUnitID {
		i.PolicyDigest = digest
		i.BusinessUnitID = businessUnitID
		i.Tools = map[string][]string{}
		changed = true
	}
	if len(paths) > 0 && !equalStrings(i.Tools[tool], paths) {
		i.Tools[tool] = paths
		changed = true
	}
	return changed
}

// Save writes the index atomically (unique temp file + rename in the same
// directory), 0600 regardless of any stale file's mode.
func (i Index) Save(dataDir string) error {
	if dataDir == "" {
		return errors.New("declared: no data dir to save into")
	}
	data, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, FileName+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, Path(dataDir))
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
