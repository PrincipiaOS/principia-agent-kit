package declared

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	idx := Index{PolicyDigest: "sha256:abc", BusinessUnitID: "personal", Tools: map[string][]string{
		"gmail_send_email": {"arguments.recipient_email"},
	}}
	if err := idx.Save(dir); err != nil {
		t.Fatalf("save: %v", err)
	}
	got := Load(dir)
	if got.PolicyDigest != "sha256:abc" || got.BusinessUnitID != "personal" {
		t.Fatalf("round trip lost the key: %+v", got)
	}
	if paths := got.PathsFor("personal", "gmail_send_email"); len(paths) != 1 {
		t.Fatalf("round trip lost the declaration: %v", paths)
	}
	if paths := got.PathsFor("other-unit", "gmail_send_email"); paths != nil {
		t.Fatalf("another business unit must see nothing: %v", paths)
	}
	// The index holds no argument values — path names only.
	if filepath.Base(Path(dir)) != FileName {
		t.Fatalf("unexpected file name: %s", Path(dir))
	}
}

// A cache is never truth: every load failure degrades to the empty index.
func TestLoadToleratesMissingCorruptAndOversized(t *testing.T) {
	dir := t.TempDir()
	if got := Load(dir); got.PolicyDigest != "" || len(got.Tools) != 0 {
		t.Errorf("missing file must load empty, got %+v", got)
	}
	if err := os.WriteFile(Path(dir), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("seed corrupt: %v", err)
	}
	if got := Load(dir); got.PolicyDigest != "" || len(got.Tools) != 0 {
		t.Errorf("corrupt file must load empty, got %+v", got)
	}
	if err := os.WriteFile(Path(dir), []byte(`{"tools":"not-a-map"}`), 0o600); err != nil {
		t.Fatalf("seed wrong shape: %v", err)
	}
	if got := Load(dir); got.PolicyDigest != "" || len(got.Tools) != 0 {
		t.Errorf("wrong-shape file must load empty, got %+v", got)
	}
	if err := os.WriteFile(Path(dir), []byte(strings.Repeat("x", maxLoadBytes+1)), 0o600); err != nil {
		t.Fatalf("seed oversized: %v", err)
	}
	if got := Load(dir); got.PolicyDigest != "" {
		t.Errorf("oversized file must load empty, got %+v", got)
	}
	if got := Load(""); got.PolicyDigest != "" {
		t.Errorf("empty data dir must load empty, got %+v", got)
	}
}

func TestObserveKeyChangeResets(t *testing.T) {
	idx := Index{PolicyDigest: "sha256:old", BusinessUnitID: "personal", Tools: map[string][]string{
		"other_tool": {"arguments.x"},
	}}
	if !idx.Observe("sha256:new", "personal", "message", []string{"arguments.recipient"}) {
		t.Errorf("a digest change is always a change")
	}
	if idx.PolicyDigest != "sha256:new" || len(idx.Tools) != 1 {
		t.Fatalf("the old key's paths must reset: %+v", idx)
	}
	if paths := idx.PathsFor("personal", "message"); len(paths) != 1 || paths[0] != "arguments.recipient" {
		t.Errorf("tool declaration lost: %v", paths)
	}
	// A business-unit change resets the same way, under the same digest.
	if !idx.Observe("sha256:new", "other-unit", "message", []string{"arguments.y"}) {
		t.Errorf("a business-unit change is always a change")
	}
	if paths := idx.PathsFor("other-unit", "message"); len(paths) != 1 || paths[0] != "arguments.y" {
		t.Errorf("declaration under the new unit lost: %v", paths)
	}
	if idx.PathsFor("personal", "message") != nil {
		t.Errorf("the previous unit's declaration must be gone")
	}
}

func TestObserveNoOpAndEmptyDigest(t *testing.T) {
	idx := Index{PolicyDigest: "sha256:a", BusinessUnitID: "personal", Tools: map[string][]string{
		"message": {"arguments.recipient"},
	}}
	if idx.Observe("sha256:a", "personal", "message", []string{"arguments.recipient"}) {
		t.Errorf("identical re-observe must be a no-op")
	}
	if idx.Observe("sha256:a", "personal", "message", nil) {
		t.Errorf("empty needs_input must not touch the tool entry")
	}
	if idx.Observe("", "personal", "message", []string{"arguments.recipient"}) {
		t.Errorf("no digest (no-pin deny) must never write")
	}
	if len(idx.Tools) != 1 {
		t.Errorf("no-op observes mutated the index: %+v", idx)
	}
}

func TestSaveFilePermissions(t *testing.T) {
	dir := t.TempDir()
	idx := Index{PolicyDigest: "sha256:a", BusinessUnitID: "personal", Tools: map[string][]string{}}
	if err := idx.Save(dir); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("index must be 0600, got %o", perm)
	}
}
