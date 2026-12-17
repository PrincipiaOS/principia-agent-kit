package extract

import (
	"strings"
	"testing"
)

func mustExtract(t *testing.T, in Input) *Extraction {
	t.Helper()
	ext, err := Extract(in)
	if err != nil {
		t.Fatalf("Extract(%s): %v", in.Tool, err)
	}
	return ext
}

// The delta-5 table: per-tool request shapes, method constants (R4), and
// the Bash/mcp coverage boundary.
func TestExtractionTable(t *testing.T) {
	cases := []struct {
		name     string
		in       Input
		want     Extraction
		wantNone bool // arguments must be empty
	}{
		{
			name: "write_absolute",
			in:   Input{Tool: "Write", Input: map[string]any{"file_path": "/tmp/a.txt"}, Cwd: "/w"},
			want: Extraction{Tool: "Write", Method: MethodWrite, Host: HostFile, Path: "/tmp/a.txt"},
		},
		{
			name: "edit_resolved_against_cwd",
			in:   Input{Tool: "Edit", Input: map[string]any{"file_path": "src/main.go"}, Cwd: "/w/proj"},
			want: Extraction{Tool: "Edit", Method: MethodEdit, Host: HostFile, Path: "/w/proj/src/main.go"},
		},
		{
			name: "webfetch_host_and_path",
			in:   Input{Tool: "WebFetch", Input: map[string]any{"url": "https://api.example.com/v1/things?x=1"}},
			want: Extraction{Tool: "WebFetch", Method: MethodFetch, Host: "api.example.com", Path: "/v1/things", Query: "x=1"},
		},
		{
			name:     "bash_unclassified",
			in:       Input{Tool: "Bash", Input: map[string]any{"command": "rm -rf /"}},
			want:     Extraction{Tool: "Bash", Method: MethodExec},
			wantNone: true,
		},
		{
			name: "mcp_passthrough",
			in:   Input{Tool: "mcp__github__create_issue", Input: map[string]any{"title": "hi", "repo": "r"}},
			want: Extraction{Tool: "mcp__github__create_issue", Method: MethodMCP},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			ext := mustExtract(t, tc.in)
			if ext.Tool != tc.want.Tool || ext.Method != tc.want.Method || ext.Host != tc.want.Host || ext.Path != tc.want.Path || ext.Query != tc.want.Query {
				t.Fatalf("extraction mismatch:\n got %+v\nwant %+v", *ext, tc.want)
			}
			if tc.in.Tool == "Write" || tc.in.Tool == "Edit" {
				if len(ext.Arguments) != 1 || ext.Arguments["path"] != tc.want.Path {
					t.Fatalf("file tool must extract exactly {path}: %+v", ext.Arguments)
				}
			}
			if tc.in.Tool == "WebFetch" {
				if ext.Arguments["host"] != tc.want.Host {
					t.Fatalf("webfetch must extract {url, host}: %+v", ext.Arguments)
				}
			}
			if tc.wantNone && len(ext.Arguments) != 0 {
				t.Fatalf("unclassified rows must extract nothing, got %+v", ext.Arguments)
			}
			if tc.in.Tool == "Bash" && strings.Contains(digestInput(t, ext), "rm -rf") {
				t.Fatalf("the raw command must never enter the request")
			}
		})
	}
}

func digestInput(t *testing.T, ext *Extraction) string {
	t.Helper()
	d, err := ext.Digest()
	if err != nil {
		t.Fatalf("digest: %v", err)
	}
	return d
}

// R14 — relative paths resolve against the hook's cwd; a relative path
// with no cwd is an extraction failure (it would dodge every bound root).
func TestRelativePathResolution(t *testing.T) {
	if ext := mustExtract(t, Input{Tool: "Write", Input: map[string]any{"file_path": "./a/../b.txt"}, Cwd: "/w/p"}); ext.Path != "/w/p/b.txt" {
		t.Fatalf("cleaned path %q, want /w/p/b.txt", ext.Path)
	}
	if _, err := Extract(Input{Tool: "Write", Input: map[string]any{"file_path": "relative.txt"}}); err == nil {
		t.Fatalf("relative path with no cwd must fail extraction")
	}
}

// Extraction failures are typed and actionable — the §9 extraction_failed
// deny renders them.
func TestExtractionFailures(t *testing.T) {
	cases := []struct {
		name string
		in   Input
	}{
		{"write_no_file_path", Input{Tool: "Write", Input: map[string]any{}}},
		{"write_file_path_not_string", Input{Tool: "Write", Input: map[string]any{"file_path": 42}}},
		{"write_empty_file_path", Input{Tool: "Write", Input: map[string]any{"file_path": "  "}}},
		{"webfetch_no_url", Input{Tool: "WebFetch", Input: map[string]any{}}},
		{"webfetch_bad_url", Input{Tool: "WebFetch", Input: map[string]any{"url": "http://[::bad"}}},
		{"webfetch_no_host", Input{Tool: "WebFetch", Input: map[string]any{"url": "not-a-url"}}},
		{"unknown_tool", Input{Tool: "NotebookEdit", Input: map[string]any{"notebook_path": "/x"}}},
		{"empty_tool", Input{Tool: " "}},
	}
	for _, tc := range cases {
		_, err := Extract(tc.in)
		if err == nil {
			t.Errorf("%s: expected an extraction failure", tc.name)
			continue
		}
		if _, ok := err.(*Error); !ok {
			t.Errorf("%s: failure must be *extract.Error, got %T", tc.name, err)
		}
	}
}

// NFR-A4 — the composite digest covers the extracted representation only.
func TestDigestShape(t *testing.T) {
	a := mustExtract(t, Input{Tool: "Write", Input: map[string]any{"file_path": "/tmp/a.txt"}, Cwd: "/w"})
	b := mustExtract(t, Input{Tool: "Write", Input: map[string]any{"file_path": "/tmp/a.txt"}, Cwd: "/other"})
	da, _ := a.Digest()
	db, _ := b.Digest()
	if da != db {
		t.Fatalf("digest must depend on the extracted representation, not the hook's cwd")
	}
	c := mustExtract(t, Input{Tool: "Write", Input: map[string]any{"file_path": "/tmp/b.txt"}, Cwd: "/w"})
	dc, _ := c.Digest()
	if da == dc {
		t.Fatalf("different paths must produce different digests")
	}
	bash1 := mustExtract(t, Input{Tool: "Bash", Input: map[string]any{"command": "ls"}})
	bash2 := mustExtract(t, Input{Tool: "Bash", Input: map[string]any{"command": "git push --force"}})
	d1, _ := bash1.Digest()
	d2, _ := bash2.Digest()
	if d1 != d2 {
		t.Fatalf("unclassified Bash calls are the same request shape — digests must match")
	}
	if len(da) != 64 {
		t.Fatalf("digest is a 64-hex sha256, got %q", da)
	}
}
