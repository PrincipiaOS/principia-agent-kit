package receipts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
)

// hermeticEnv points the config paths at the test dir so cfg.Save() (the
// watermark cursor and dropped counter persist there) never touches the
// user's real config.
func hermeticEnv(t *testing.T, dir string) {
	t.Helper()
	t.Setenv(config.EnvConfigPath, filepath.Join(dir, "config.toml"))
	t.Setenv(config.EnvDataHome, dir)
}

func testRecord(session, tool string, n int) *Record {
	return &Record{
		ReceiptID: fmt.Sprintf("rcpt_%016x", n),
		Time:      "2026-12-17T00:00:00Z",
		Identity: Identity{
			Vendor:       "principia-cli",
			Organization: "org_test",
			Agent:        "claude-code",
			Session:      session,
		},
		RequestDigest: fmt.Sprintf("%064x", n),
		Method:        "WRITE",
		Host:          "file",
		Path:          "/tmp/x",
		Tool:          tool,
		Verdict:       "allow",
		Code:          CodeOK,
		Shadow:        true,
	}
}

func openTestBuffer(t *testing.T, dir string) (*Buffer, *config.Config, string) {
	t.Helper()
	hermeticEnv(t, dir)
	cfg := &config.Config{ChainID: "chn_test000000000000", BufferPath: filepath.Join(dir, "receipts.jsonl")}
	b, err := Open(cfg.BufferPath, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { b.Close() })
	return b, cfg, cfg.BufferPath
}

// G5 — chain continuity: reopen resumes seq and prev_hash; VerifyFile
// re-hashes every record; attempt counters resume per (session, tool).
func TestBufferChainContinuityAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	b, cfg, path := openTestBuffer(t, dir)
	for i := 1; i <= 5; i++ {
		if err := b.Append(testRecord("s1", "Write", i)); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	b2, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	rec := testRecord("s1", "Write", 6)
	if err := b2.Append(rec); err != nil {
		t.Fatalf("append after reopen: %v", err)
	}
	if rec.Seq != 6 {
		t.Fatalf("seq %d after reopen, want 6", rec.Seq)
	}
	if rec.Attempt != 6 {
		t.Fatalf("attempt %d after reopen, want 6 (per-(session,tool) counter resumed)", rec.Attempt)
	}
	b2.Close()

	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify after reopen: %v", err)
	}
	snap, err := Scan(path, 0, 0, 10)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if snap.Count != 6 || snap.LastSeq != 6 {
		t.Fatalf("count=%d lastSeq=%d, want 6/6", snap.Count, snap.LastSeq)
	}
}

// G5 — a foreign chain_id in an existing buffer fails closed rather than
// forking the chain (ledger R7).
func TestBufferRejectsForeignChainID(t *testing.T) {
	dir := t.TempDir()
	b, _, path := openTestBuffer(t, dir)
	if err := b.Append(testRecord("s1", "Write", 1)); err != nil {
		t.Fatalf("append: %v", err)
	}
	b.Close()

	_, err := Open(path, "chn_different00000000", Options{})
	if err == nil || !strings.Contains(err.Error(), "chain_id") {
		t.Fatalf("expected a chain_id refusal, got %v", err)
	}
}

// G5 — buffer loss with a surviving watermark: seq continues past the
// watermark so the server never sees a colliding (chain_id, seq) pair
// (ledger R7); the chain re-roots at Genesis, which checkLink admits.
func TestBufferSeqNeverResetsBelowWatermark(t *testing.T) {
	dir := t.TempDir()
	hermeticEnv(t, dir)
	path := filepath.Join(dir, "receipts.jsonl")
	cfg := &config.Config{ChainID: "chn_test000000000000", BufferPath: path, WatermarkSeq: 5}

	b, err := Open(path, cfg.ChainID, Options{Config: cfg, Watermark: cfg.WatermarkSeq})
	if err != nil {
		t.Fatalf("open empty with watermark: %v", err)
	}
	rec := testRecord("s1", "Write", 1)
	if err := b.Append(rec); err != nil {
		t.Fatalf("append: %v", err)
	}
	if rec.Seq != 6 {
		t.Fatalf("seq %d, want 6 (watermark+1)", rec.Seq)
	}
	if rec.PrevHash != GenesisHash {
		t.Fatalf("re-rooted chain must carry GenesisHash, got %.12s…", rec.PrevHash)
	}
	b.Close()
	if err := VerifyFile(path); err != nil {
		t.Fatalf("re-rooted chain must verify: %v", err)
	}
}

// G2 — torn tail: a kill mid-write leaves partial bytes; the next open
// repairs them and the chain continues. A complete-but-unended record is
// accepted, not dropped.
func TestBufferTornTailRepaired(t *testing.T) {
	dir := t.TempDir()
	b, cfg, path := openTestBuffer(t, dir)
	if err := b.Append(testRecord("s1", "Write", 1)); err != nil {
		t.Fatalf("append: %v", err)
	}
	b.Close()

	// Kill simulation 1: full record, newline lost.
	raw, _ := os.ReadFile(path)
	line := raw[0 : len(raw)-1]
	if err := os.WriteFile(path, line, 0o600); err != nil {
		t.Fatalf("write unended: %v", err)
	}

	b2, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("reopen with unended line: %v", err)
	}
	if b2.TornTails() != 0 {
		t.Fatalf("a complete-but-unended record must be accepted, not reported torn")
	}
	if err := b2.Append(testRecord("s1", "Write", 2)); err != nil {
		t.Fatalf("append: %v", err)
	}
	b2.Close()
	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// Kill simulation 2: a genuinely torn fragment (half a line).
	raw, _ = os.ReadFile(path)
	fragment := append(raw, []byte(`{"type":"receipt","chain_id":"chn_te`)...)
	if err := os.WriteFile(path, fragment, 0o600); err != nil {
		t.Fatalf("write fragment: %v", err)
	}
	b3, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("reopen with torn tail: %v", err)
	}
	if b3.TornTails() != 1 {
		t.Fatalf("TornTails()=%d, want 1", b3.TornTails())
	}
	if err := b3.Append(testRecord("s1", "Write", 3)); err != nil {
		t.Fatalf("append after repair: %v", err)
	}
	b3.Close()
	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify after repair: %v", err)
	}
	snap, _ := Scan(path, 0, 0, 10)
	if snap.Count != 3 || snap.TornTail {
		t.Fatalf("count=%d torn=%v, want 3/false", snap.Count, snap.TornTail)
	}
}

// G2 — corruption mid-file (not the tail) fails closed on open.
func TestBufferMidFileCorruptionFailsClosed(t *testing.T) {
	dir := t.TempDir()
	b, cfg, path := openTestBuffer(t, dir)
	for i := 1; i <= 3; i++ {
		if err := b.Append(testRecord("s1", "Write", i)); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	b.Close()

	raw, _ := os.ReadFile(path)
	corrupt := []byte(raw)
	for i := 0; i < 20; i++ {
		corrupt[i] = 'x' // mangles the first line's JSON in place
	}
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, err := Open(path, cfg.ChainID, Options{Config: cfg}); err == nil {
		t.Fatalf("expected open to fail closed on mid-file corruption")
	}
}

// G2 — the real kill: a subprocess appends in a loop and gets SIGKILLed at
// an arbitrary byte boundary; the buffer must reopen parseable, verify,
// and continue the chain (launch plan §11.3; the launch gate E2E wraps
// this at the plugin level later).
func TestBufferSurvivesKillMidWrite(t *testing.T) {
	if os.Getenv("GO_HELPER_WRITER") == "1" {
		// Helper process: append until SIGKILLed. The parent passes its
		// own buffer path — t.TempDir() would mint a different directory
		// in this fresh process. A small cap (GO_HELPER_CAP) keeps
		// rotation firing during the loop so the kill can land inside
		// rotateIfNeededLocked as well as between plain appends.
		path := os.Getenv("GO_HELPER_PATH")
		chainID := "chn_killtest0000000000"
		capBytes := int64(config.DefaultBufferCapBytes)
		if v := os.Getenv("GO_HELPER_CAP"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				capBytes = n
			}
		}
		cfg := &config.Config{ChainID: chainID, BufferPath: path, BufferCapBytes: capBytes}
		b, err := Open(path, chainID, Options{Config: cfg})
		if err != nil {
			os.Exit(3)
		}
		for i := 1; ; i++ {
			if err := b.Append(testRecord("s1", "Write", i)); err != nil {
				os.Exit(4)
			}
			// Liveness heartbeat: file size is not a reliable progress
			// signal once rotation bounds the buffer below the parent's
			// old kill threshold.
			if i%25 == 0 {
				_ = os.WriteFile(path+".beat", []byte(strconv.Itoa(i)), 0o600)
			}
		}
	}

	dir := t.TempDir()
	// Round 1: default cap (kill lands between plain appends). Round 2:
	// a 2 KiB cap so rotation fires continuously during the loop — the
	// kill can then land inside rotateIfNeededLocked too.
	for _, capBytes := range []int64{0, 2048} {
		killRound(t, dir, capBytes)
	}
}

func killRound(t *testing.T, dir string, capBytes int64) {
	t.Helper()
	path := filepath.Join(dir, fmt.Sprintf("receipts-%d.jsonl", capBytes))
	chainID := "chn_killtest0000000000"

	cmd := exec.Command(os.Args[0], "-test.run=TestBufferSurvivesKillMidWrite")
	cmd.Env = append(os.Environ(),
		"GO_HELPER_WRITER=1",
		"GO_HELPER_PATH="+path,
		"GO_HELPER_CAP="+strconv.FormatInt(capBytes, 10),
		config.EnvConfigPath+"="+filepath.Join(dir, fmt.Sprintf("config-%d.toml", capBytes)),
		config.EnvDataHome+"="+dir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}

	// Wait until the helper's heartbeat proves progress, then SIGKILL it
	// at an arbitrary byte boundary.
	deadline := time.Now().Add(15 * time.Second)
	killed := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path + ".beat"); err == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			killed = true
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !killed {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("helper never wrote enough to kill against")
	}

	b, err := Open(path, chainID, Options{})
	if err != nil {
		info, _ := os.Stat(path)
		size := int64(-1)
		if info != nil {
			size = info.Size()
		}
		t.Fatalf("reopen after SIGKILL: %v (file %d bytes)", err, size)
	}
	resumedSeq := b.seq
	b.Close()

	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify after kill: %v", err)
	}
	snap, err := Scan(path, 0, 0, 1)
	if err != nil {
		t.Fatalf("scan after kill: %v", err)
	}
	// With the default cap the kill always lands between plain appends, so
	// records must survive; with the small cap the kill can land inside a
	// rotation's truncate→rewrite window, where an empty-after-repair file
	// is a legal outcome.
	if snap.Count == 0 && capBytes == 0 {
		t.Fatalf("no receipts survived the kill")
	}
	if snap.TornTail {
		t.Fatalf("reopen must repair the torn tail — reader still reports one")
	}
	if snap.LastSeq != resumedSeq {
		t.Fatalf("scan lastSeq=%d, reopened chain seq=%d", snap.LastSeq, resumedSeq)
	}

	// The chain continues after the kill.
	b2, err := Open(path, chainID, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer b2.Close()
	rec := testRecord("s1", "Write", int(resumedSeq)+1)
	if err := b2.Append(rec); err != nil {
		t.Fatalf("append after kill: %v", err)
	}
	if rec.Seq != resumedSeq+1 {
		t.Fatalf("seq %d, want %d", rec.Seq, resumedSeq+1)
	}
	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify after post-kill append: %v", err)
	}
}

// G6 — rotation drops the synced prefix, keeps the chain verifiable, and
// seq keeps rising.
func TestBufferRotationDropsSyncedPrefix(t *testing.T) {
	dir := t.TempDir()
	hermeticEnv(t, dir) // rotation saves the cursor — keep it out of the real config
	path := filepath.Join(dir, "receipts.jsonl")
	cfg := &config.Config{ChainID: "chn_rot00000000000000", BufferPath: path, BufferCapBytes: 2048}

	b, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()

	for i := 1; i <= 10; i++ {
		if err := b.Append(testRecord("s1", "Write", i)); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		if i == 4 {
			b.MarkSynced(4) // seq 1-4 become droppable
		}
	}
	// Rotation runs lazily, before the append that finds the file at the
	// cap — force it with one more record.
	if err := b.Append(testRecord("s1", "Write", 11)); err != nil {
		t.Fatalf("append 11: %v", err)
	}

	snap, err := Scan(path, b.Watermark(), cfg.DroppedReceipts, 20)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	// Rotation bounds growth to the cap plus one in-flight record; the
	// final append of this test can push one record past the cap again.
	if snap.Bytes >= 2048+800 {
		t.Fatalf("rotation did not bound the buffer: %d bytes", snap.Bytes)
	}
	// Bookkeeping: kept lines + loudly-dropped unsynced + pruned-synced ==
	// everything appended (synced prefix drops are uploads, not losses).
	if snap.Count+int(cfg.DroppedReceipts)+int(b.SyncedPruned()) != 11 {
		t.Fatalf("kept %d + dropped %d + pruned %d != 11 appended",
			snap.Count, cfg.DroppedReceipts, b.SyncedPruned())
	}
	if b.SyncedPruned() != 4 {
		t.Fatalf("pruned synced %d, want 4 (the watermark-bounded prefix)", b.SyncedPruned())
	}
	if err := VerifyFile(path); err != nil {
		t.Fatalf("chain broke across rotation: %v", err)
	}
	if snap.LastSeq != 11 {
		t.Fatalf("lastSeq %d, want 11 — newest records must survive", snap.LastSeq)
	}
	rec := testRecord("s1", "Write", 12)
	if err := b.Append(rec); err != nil {
		t.Fatalf("append after rotation: %v", err)
	}
	if rec.Seq != 12 {
		t.Fatalf("seq %d after rotation, want 12 (monotonic)", rec.Seq)
	}
	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify after post-rotation append: %v", err)
	}
	// Reopen must also accept the rotated root (first record seq > 1).
	b.Close()
	b2, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("reopen rotated buffer: %v", err)
	}
	b2.Close()
}

// G6 — the FR-A7 exception, stated loudly: when unsynced records alone
// exceed the cap, the oldest unsynced drop and the counter persists to
// config so `status` can surface it.
func TestBufferRotationOverflowDropsUnsyncedLoudly(t *testing.T) {
	dir := t.TempDir()
	hermeticEnv(t, dir)
	path := filepath.Join(dir, "receipts.jsonl")
	cfg := &config.Config{ChainID: "chn_over0000000000000", BufferPath: path, BufferCapBytes: 1024}

	b, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer b.Close()

	for i := 1; i <= 8; i++ {
		if err := b.Append(testRecord("s1", "Write", i)); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	if cfg.DroppedReceipts == 0 {
		t.Fatalf("unsynced overflow must increment the dropped counter (got %d)", cfg.DroppedReceipts)
	}
	if err := VerifyFile(path); err != nil {
		t.Fatalf("chain broke across overflow rotation: %v", err)
	}
	snap, err := Scan(path, 0, cfg.DroppedReceipts, 20)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if snap.DroppedFromConfig == 0 {
		t.Fatalf("scan must surface the persisted dropped counter")
	}
	if snap.Count+int(cfg.DroppedReceipts) != 8 {
		t.Fatalf("kept %d + dropped %d != 8", snap.Count, cfg.DroppedReceipts)
	}
}

// G5 — the watermark contract end to end: never advances on a failed
// upload; advances only through successful batches; persists the cursor
// (FR-A7, §7 config-side cursor).
func TestFlushWatermarkContract(t *testing.T) {
	dir := t.TempDir()
	b, cfg, path := openTestBuffer(t, dir)
	for i := 1; i <= 5; i++ {
		if err := b.Append(testRecord("s1", "Write", i)); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	up := uploaderFunc(func(records []*Record) error {
		return fmt.Errorf("backend unreachable (simulated)")
	})
	res, err := Flush(b, up, 2)
	if err == nil {
		t.Fatalf("flush must fail against a down backend")
	}
	if res.Watermark != 0 || res.Uploaded != 0 {
		t.Fatalf("watermark=%d uploaded=%d after failed flush — the watermark advanced on failure", res.Watermark, res.Uploaded)
	}
	if b.Dropped() != 0 {
		t.Fatalf("failed uploads are retained, not dropped (dropped=%d)", b.Dropped())
	}
	snap, _ := Scan(path, cfg.WatermarkSeq, 0, 10)
	if snap.Unsynced != 5 {
		t.Fatalf("unsynced=%d, want 5 — receipts were lost", snap.Unsynced)
	}

	// Partial success: batch 1 (2 records) succeeds, batch 2 fails.
	var calls int
	up2 := uploaderFunc(func(records []*Record) error {
		calls++
		if calls == 2 {
			return fmt.Errorf("429 quota (simulated)")
		}
		return nil
	})
	res, err = Flush(b, up2, 2)
	if err == nil {
		t.Fatalf("second batch must fail")
	}
	if res.Watermark != 2 || res.Uploaded != 2 {
		t.Fatalf("watermark=%d uploaded=%d, want 2/2 through the last successful batch", res.Watermark, res.Uploaded)
	}
	if cfg.WatermarkSeq != 2 {
		t.Fatalf("config watermark %d, want 2 (persisted cursor)", cfg.WatermarkSeq)
	}
	snap, _ = Scan(path, cfg.WatermarkSeq, 0, 10)
	if snap.Unsynced != 3 {
		t.Fatalf("unsynced=%d, want 3", snap.Unsynced)
	}

	// Full success drains and persists.
	res, err = Flush(b, up2, 2)
	if err != nil {
		t.Fatalf("final flush: %v", err)
	}
	if res.Watermark != 5 || res.Remaining != 0 {
		t.Fatalf("watermark=%d remaining=%d, want 5/0", res.Watermark, res.Remaining)
	}
	if cfg.WatermarkSeq != 5 {
		t.Fatalf("config watermark %d, want 5", cfg.WatermarkSeq)
	}
}

// G6 — rotation fires under disk pressure, so the REWRITE itself can fail:
// the kept suffix must be counted lost, the chain must reset honestly (no
// appends linking to hashes no longer on disk), and the buffer must stay
// openable.
func TestRotationRewriteFailureCountsAndRecovers(t *testing.T) {
	dir := t.TempDir()
	hermeticEnv(t, dir)
	path := filepath.Join(dir, "receipts.jsonl")
	cfg := &config.Config{ChainID: "chn_rotfail000000000", BufferPath: path, BufferCapBytes: 1024}

	b, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	for i := 1; i <= 5; i++ {
		if err := b.Append(testRecord("s1", "Write", i)); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	// Force the next rotation's rewrite to fail.
	b.mu.Lock()
	b.w = failingWriter{}
	b.mu.Unlock()
	err = b.Append(testRecord("s1", "Write", 6))
	if err == nil || !strings.Contains(err.Error(), "rewrite") {
		b.Close()
		t.Fatalf("rotation rewrite must fail under injection, got %v", err)
	}
	lost := int(cfg.DroppedReceipts)
	if lost == 0 {
		b.Close()
		t.Fatalf("the rewrite failure must count the kept receipts lost (delta 7 loud-loss rule)")
	}
	b.Close()

	// The buffer reopens cleanly and the chain continues from the reset
	// state (seq seeded from the watermark, prev = Genesis).
	if err := VerifyFile(path); err != nil {
		t.Fatalf("the truncated buffer must stay a verifiable (empty) chain: %v", err)
	}
	b2, err := Open(path, cfg.ChainID, Options{Config: cfg})
	if err != nil {
		t.Fatalf("reopen after rewrite failure: %v", err)
	}
	defer b2.Close()
	rec := testRecord("s1", "Write", 99)
	if err := b2.Append(rec); err != nil {
		t.Fatalf("append after recovery: %v", err)
	}
	if rec.Seq != cfg.WatermarkSeq+1 || rec.PrevHash != GenesisHash {
		t.Fatalf("post-failure chain did not re-root honestly: seq %d prev %.12s, want %d/Genesis", rec.Seq, rec.PrevHash, cfg.WatermarkSeq+1)
	}
	if err := VerifyFile(path); err != nil {
		t.Fatalf("verify after recovery append: %v", err)
	}
	_ = lost
}

// G5 regression — the brick the round-1 review tightening introduced: a
// chain whose seq-1 record roots at Genesis, then a SUCCESSFUL flush
// advances the watermark past 1 — every later Open must still accept the
// file (a Genesis-rooted first record at or below the watermark is a
// synced prefix, not a re-root), or every subsequent check drops its
// receipt forever.
func TestReopenAfterSyncWithGenesisRootOnDisk(t *testing.T) {
	for _, lossSeq := range []uint64{0, 4} {
		lossSeq := lossSeq
		t.Run(fmt.Sprintf("loss_seq_%d", lossSeq), func(t *testing.T) {
			dir := t.TempDir()
			hermeticEnv(t, dir)
			path := filepath.Join(dir, "receipts.jsonl")
			cfg := &config.Config{ChainID: "chn_genesis0000000000", BufferPath: path}

			b, err := Open(path, cfg.ChainID, Options{Config: cfg, Watermark: lossSeq})
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			for i := 1; i <= 5; i++ {
				if err := b.Append(testRecord("s1", "Write", i)); err != nil {
					t.Fatalf("append %d: %v", i, err)
				}
			}
			if lossSeq > 0 && b.seq != lossSeq+5 {
				t.Fatalf("seq %d after 5 appends from watermark %d, want %d", b.seq, lossSeq, lossSeq+5)
			}
			b.Close()

			// A successful flush advances the watermark past the
			// Genesis-rooted first record still on disk.
			up := uploaderFunc(func(records []*Record) error { return nil })
			b2, err := Open(path, cfg.ChainID, Options{Config: cfg, Watermark: lossSeq})
			if err != nil {
				t.Fatalf("open before flush: %v", err)
			}
			res, err := Flush(b2, up, 100)
			if err != nil || res.Watermark != b2.seq {
				b2.Close()
				t.Fatalf("flush: %v watermark %d", err, res.Watermark)
			}
			b2.Close()
			if cfg.WatermarkSeq < 1 {
				t.Fatalf("watermark did not advance: %d", cfg.WatermarkSeq)
			}

			// THE brick: reopen with the watermark now past the on-disk
			// Genesis root.
			b3, err := Open(path, cfg.ChainID, Options{Config: cfg, Watermark: cfg.WatermarkSeq})
			if err != nil {
				t.Fatalf("reopen after sync must not reject a synced Genesis prefix: %v", err)
			}
			rec := testRecord("s1", "Write", 99)
			if err := b3.Append(rec); err != nil {
				b3.Close()
				t.Fatalf("append after reopen: %v", err)
			}
			b3.Close()
			if err := VerifyFile(path); err != nil {
				t.Fatalf("verify after sync+reopen: %v", err)
			}
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write(p []byte) (int, error) {
	return 0, fmt.Errorf("simulated disk-full during rotation rewrite")
}

type uploaderFunc func([]*Record) error

func (f uploaderFunc) Upload(records []*Record) error { return f(records) }
