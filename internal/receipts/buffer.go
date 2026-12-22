// Package receipts records every decision the CLI makes as an append-only,
// SHA-256 hash-chained JSONL buffer (docs/cli-design.md §7, FR-A7). One
// writer session at a time — a check invocation holds an exclusive flock on
// `path + ".lock"` from Open to Close, so parallel Claude Code hook calls
// serialize; readers (`status`) never lock and tolerate a torn tail.
//
// Writer properties: single-writer O_APPEND line-buffered writes; a kill
// mid-write can only truncate the tail — the next open repairs it (accepts
// a complete trailing line, otherwise truncates the torn bytes and reports
// the count). An append failure NEVER blocks or denies the call (ledger
// R13): the verdict is already in hand; the drop is counted in
// DroppedReceipts and surfaced by `status`. Rotation (delta 7): at the cap
// the synced prefix drops first; if unsynced records alone exceed the cap,
// the oldest unsynced drop with a loud dropped counter — the single
// bounded-disk exception to the never-loses-a-receipt promise. Rotation
// rewrites in place under the session lock (ftruncate + rewrite, no rename:
// a rename would orphan the fd this session appends through).
package receipts

import (
	"bytes"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
)

// Options configures a Buffer. Config, when set, is the persistence side of
// the watermark cursor and the dropped counter (§7: a config-side cursor,
// not policy state) — the buffer writes through it on MarkSynced and on
// rotation/append drops, so a short-lived check process never loses the
// bookkeeping.
type Options struct {
	Config    *config.Config
	Watermark uint64 // sync cursor: seq ≤ Watermark are uploaded
}

// Buffer is a hash-chained JSONL receipt sink for one writer session.
type Buffer struct {
	mu     sync.Mutex
	f      *os.File
	w      io.Writer // the append sink; = f, swappable in tests for fault injection
	lock   *os.File
	path   string
	closed bool

	chainID  string
	seq      uint64
	lastHash string
	attempts map[attemptKey]uint64

	watermark uint64
	cfg       *config.Config

	dropped      uint64 // receipts LOST this session (rotation overflow or failed append)
	prunedSynced uint64 // receipts dropped this session as already-synced prefix (uploads, not losses)
	tornTails    int    // torn tail repairs observed at Open
}

type attemptKey struct {
	session string
	tool    string
}

// Open opens (creating if needed) the buffer for appending. The existing
// file is scanned to resume seq, prev_hash, and the per-(session, tool)
// attempt counters; a torn trailing line is repaired (complete-but-unended
// line accepted, torn bytes truncated); structural corruption mid-file
// fails closed.
func Open(path, chainID string, opts Options) (*Buffer, error) {
	if chainID == "" {
		return nil, fmt.Errorf("open receipt buffer: empty chain id (config must pin it, ledger R7)")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create receipts dir: %w", err)
		}
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open receipts lock: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock receipts buffer: %w", err)
	}

	b := &Buffer{
		path:      path,
		lock:      lock,
		chainID:   chainID,
		lastHash:  GenesisHash,
		attempts:  map[attemptKey]uint64{},
		watermark: opts.Watermark,
		cfg:       opts.Config,
	}
	if b.cfg != nil {
		b.watermark = max64(b.watermark, b.cfg.WatermarkSeq)
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		b.releaseLock()
		return nil, fmt.Errorf("open receipts buffer: %w", err)
	}
	b.f = f
	b.w = f

	if err := b.resume(); err != nil {
		b.releaseLock()
		f.Close()
		return nil, err
	}
	return b, nil
}

// resume scans the existing file, repairing a torn tail and continuing the
// chain. seq never resets below the watermark cursor: a lost buffer with a
// surviving config keeps issuing fresh (chain_id, seq) pairs the server has
// never deduped against (ledger R7).
func (b *Buffer) resume() error {
	raw, err := os.ReadFile(b.path)
	if err != nil {
		if os.IsNotExist(err) {
			b.seq = b.watermark
			return nil
		}
		return fmt.Errorf("read receipts buffer: %w", err)
	}
	if len(raw) == 0 {
		b.seq = b.watermark
		return nil
	}

	var last *Record
	pos := 0
	for pos < len(raw) {
		nl := bytes.IndexByte(raw[pos:], '\n')
		if nl == -1 {
			break // trailing fragment — the torn-tail path below
		}
		line := raw[pos : pos+nl]
		pos += nl + 1
		rec, err := parseLine(line)
		if err != nil {
			return fmt.Errorf("receipts buffer corrupt at byte %d: %w", pos-1-nl, err)
		}
		if err := b.checkLink(rec, last); err != nil {
			return fmt.Errorf("receipts buffer corrupt at byte %d: %w", pos-1-nl, err)
		}
		b.track(rec)
		last = rec
	}

	if pos < len(raw) {
		fragment := raw[pos:]
		rec, perr := parseLine(fragment)
		accepted := false
		if perr == nil {
			if err := b.checkLink(rec, last); err == nil {
				// A complete record whose trailing newline was lost to the
				// kill: accept it and restore the newline.
				if _, werr := b.f.Write([]byte("\n")); werr == nil {
					b.track(rec)
					last = rec
					accepted = true
				}
			}
		}
		if !accepted {
			// Torn tail: kill mid-write. Truncate to the last complete
			// line — the bytes were never a receipt.
			if err := b.f.Truncate(int64(pos)); err != nil {
				return fmt.Errorf("truncate torn receipt tail: %w", err)
			}
			b.tornTails++
		}
	}

	if last != nil {
		// Detectable external damage (truncation/rollback below the
		// watermark): failing closed HERE keeps it a precise corruption
		// error instead of a delayed brick — the next append would emit a
		// gap every later Open rejects.
		if last.Seq < b.watermark {
			return fmt.Errorf("receipts buffer ends at seq %d, below the watermark %d — the tail was truncated or rolled back; refusing to continue the chain", last.Seq, b.watermark)
		}
		b.seq = last.Seq
		b.lastHash = last.Hash
	} else {
		b.seq = b.watermark
	}
	return nil
}

func parseLine(line []byte) (*Record, error) {
	if len(bytes.TrimSpace(line)) == 0 {
		return nil, fmt.Errorf("empty line")
	}
	var rec Record
	if err := json.Unmarshal(line, &rec); err != nil {
		return nil, fmt.Errorf("unparseable receipt line: %w", err)
	}
	if rec.RecordType != "receipt" {
		return nil, fmt.Errorf("unsupported record type %q", rec.RecordType)
	}
	return &rec, nil
}

// checkLink verifies structural chain continuity against the previous
// record (seq contiguity + prev_hash linkage + prev-hash shape). Content
// hashes are computed at write time; full re-hash verification is
// VerifyFile's job (offline), not the per-call hot path's.
//
// The first record admits exactly two re-rooted shapes: a rotated buffer
// whose dropped prefix it references (seq > 1, prev = dropped history,
// never Genesis) and a re-rooted chain after buffer loss (seq =
// watermark+1, prev = Genesis). From the second record on, linkage is
// strict.
func (b *Buffer) checkLink(rec, prev *Record) error {
	if rec.ChainID != b.chainID {
		return fmt.Errorf("receipt seq %d carries chain_id %q, config has %q — refuse to fork the chain", rec.Seq, rec.ChainID, b.chainID)
	}
	if len(rec.Hash) != 64 {
		return fmt.Errorf("receipt seq %d has no well-formed hash", rec.Seq)
	}
	if prev == nil {
		if rec.Seq == 0 {
			return fmt.Errorf("first receipt has seq 0")
		}
		if len(rec.PrevHash) != 64 {
			return fmt.Errorf("receipt seq %d has no well-formed prev_hash", rec.Seq)
		}
		if rec.Seq == 1 && rec.PrevHash != GenesisHash {
			return fmt.Errorf("first receipt at seq 1 must root at GenesisHash")
		}
		// A Genesis-rooted first record AT OR BELOW the watermark is an
		// already-synced prefix — the normal state after the first flush —
		// not a re-root to reject. Only a Genesis root AHEAD of the legal
		// cursor is corruption; genuine rollback is caught by the
		// last.Seq < watermark check in resume.
		if rec.PrevHash == GenesisHash && rec.Seq > b.watermark+1 {
			return fmt.Errorf("receipt seq %d re-roots at GenesisHash ahead of the watermark cursor (%d)", rec.Seq, b.watermark+1)
		}
		return nil
	}
	if rec.Seq != prev.Seq+1 {
		return fmt.Errorf("receipt seq %d out of order (want %d)", rec.Seq, prev.Seq+1)
	}
	if rec.PrevHash != prev.Hash {
		return fmt.Errorf("receipt seq %d prev_hash does not link the chain", rec.Seq)
	}
	return nil
}

func (b *Buffer) track(rec *Record) {
	if rec.Identity.Session == "" || rec.Tool == "" {
		return
	}
	k := attemptKey{session: rec.Identity.Session, tool: rec.Tool}
	if rec.Attempt > b.attempts[k] {
		b.attempts[k] = rec.Attempt
	}
}

// Append chains and writes one receipt. The in-memory chain state advances
// only after the record bytes are on disk. A write failure increments the
// dropped counter (persisted via config) and returns the error for the
// caller to report calmly — it must never change the verdict (R13).
func (b *Buffer) Append(rec *Record) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return fmt.Errorf("append receipt: buffer is closed")
	}

	rec.RecordType = "receipt"
	rec.ChainID = b.chainID
	if rec.ReceiptID == "" {
		rec.ReceiptID = NewReceiptID()
	}
	if rec.Time == "" {
		rec.Time = time.Now().UTC().Format(time.RFC3339Nano)
	}

	nextSeq := b.seq + 1
	rec.Seq = nextSeq
	rec.PrevHash = b.lastHash
	rec.Hash = ""

	var ak attemptKey
	var nextAttempt uint64
	track := rec.Attempt == 0 && rec.Tool != "" && rec.Identity.Session != ""
	if track {
		ak = attemptKey{session: rec.Identity.Session, tool: rec.Tool}
		nextAttempt = b.attempts[ak] + 1
		rec.Attempt = nextAttempt
	}

	noHash, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode receipt for hashing: %w", err)
	}
	digest, err := hashRecordJSON(noHash)
	if err != nil {
		return fmt.Errorf("hash receipt: %w", err)
	}
	rec.Hash = digest

	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode receipt: %w", err)
	}

	if err := b.rotateIfNeededLocked(); err != nil {
		// The rotation failure already counted whatever IT lost; the
		// triggering record never made it to disk either — count it.
		b.countDrop(1, "append lost to rotation failure")
		return err
	}
	if _, err := b.w.Write(append(line, '\n')); err != nil {
		b.countDrop(1, "append failed")
		return fmt.Errorf("append receipt: %w", err)
	}

	// Commit chain state only after the record bytes are written.
	b.seq = nextSeq
	b.lastHash = digest
	if track {
		b.attempts[ak] = nextAttempt
	}
	return nil
}

// rotateIfNeededLocked rewrites the buffer in place when it has reached the
// cap (delta 7): the synced prefix (seq ≤ watermark) drops first; if the
// unsynced suffix alone exceeds the cap, the oldest unsynced drop with a
// loud dropped counter. Prefix-only drops keep the hash chain contiguous.
func (b *Buffer) rotateIfNeededLocked() error {
	capBytes := int64(config.DefaultBufferCapBytes)
	if b.cfg != nil && b.cfg.BufferCapBytes > 0 {
		capBytes = b.cfg.BufferCapBytes
	}
	info, err := b.f.Stat()
	if err != nil {
		return fmt.Errorf("stat receipts buffer: %w", err)
	}
	if info.Size() < capBytes {
		return nil
	}

	raw, err := os.ReadFile(b.path)
	if err != nil {
		return fmt.Errorf("read receipts buffer for rotation: %w", err)
	}

	// Collect complete lines with their byte offsets; a torn tail (if any)
	// is dropped by the rewrite.
	type line struct {
		rec        *Record
		start, end int64
	}
	var lines []line
	pos := int64(0)
	for pos < int64(len(raw)) {
		nl := bytes.IndexByte(raw[pos:], '\n')
		if nl == -1 {
			break
		}
		rec, err := parseLine(raw[pos : pos+int64(nl)])
		if err != nil {
			return fmt.Errorf("receipts buffer corrupt during rotation: %w", err)
		}
		lines = append(lines, line{rec: rec, start: pos, end: pos + int64(nl) + 1})
		pos += int64(nl) + 1
	}

	// Synced records drop first; then the oldest unsynced until the kept
	// suffix fits the cap.
	keep := 0
	for keep < len(lines) && lines[keep].rec.Seq <= b.watermark {
		keep++
	}
	b.prunedSynced += uint64(keep)
	keptBytes := int64(0)
	if keep < len(lines) {
		keptBytes = int64(len(raw)) - lines[keep].start
	}
	droppedUnsynced := 0
	for keep < len(lines) && keptBytes >= capBytes {
		keptBytes -= lines[keep].end - lines[keep].start
		keep++
		droppedUnsynced++
	}
	if droppedUnsynced > 0 {
		b.countDrop(droppedUnsynced, fmt.Sprintf("rotation dropped %d unsynced receipts", droppedUnsynced))
	}
	if keep >= len(lines) {
		// Everything dropped: reset to an empty file, seq seeded from the
		// watermark.
		if err := b.f.Truncate(0); err != nil {
			return fmt.Errorf("truncate receipts buffer during rotation: %w", err)
		}
		b.seq = b.watermark
		b.lastHash = GenesisHash
		return nil
	}

	kept := raw[lines[keep].start:]
	if err := b.f.Truncate(0); err != nil {
		return fmt.Errorf("truncate receipts buffer during rotation: %w", err)
	}
	// The fd is O_APPEND, so a plain write lands at offset 0 on the freshly
	// truncated file — and WriteAt would be refused on an O_APPEND fd.
	if _, err := b.w.Write(kept); err != nil {
		// Rotation fires under disk pressure (the file is at cap), so the
		// rewrite itself can fail: reset the chain honestly — the kept
		// suffix is lost and must be counted (delta 7's loud-loss rule),
		// and the next append must not link to hashes no longer on disk.
		_ = b.f.Truncate(0)
		b.seq = b.watermark
		b.lastHash = GenesisHash
		b.countDrop(len(lines)-keep, fmt.Sprintf("rotation rewrite failed; %d kept receipts lost", len(lines)-keep))
		return fmt.Errorf("rewrite receipts buffer during rotation: %w", err)
	}
	return nil
}

// countDrop records lost receipts loudly: the in-memory counter plus the
// config persistence when available (the check process is short-lived; the
// counter must outlive it to surface in `status`). A config-save failure is
// swallowed — the drop is counted either way and must not mask the
// original error.
func (b *Buffer) countDrop(n int, reason string) {
	b.dropped += uint64(n)
	if b.cfg == nil {
		return
	}
	b.cfg.DroppedReceipts += uint64(n)
	_ = b.cfg.Save()
	_ = reason
}

// MarkSynced advances the watermark to seq — the caller does this only
// after a successful upload (FR-A7: the watermark never advances on a
// failed sync). Returns the effective watermark; it never moves backwards.
func (b *Buffer) MarkSynced(seq uint64) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	if seq <= b.watermark {
		return b.watermark
	}
	b.watermark = seq
	if b.cfg != nil && seq > b.cfg.WatermarkSeq {
		b.cfg.WatermarkSeq = seq
		_ = b.cfg.Save()
	}
	return b.watermark
}

// Watermark returns the current sync cursor.
func (b *Buffer) Watermark() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.watermark
}

// Dropped returns receipts lost this session (append failures, rotation
// overflow), on top of the persisted counter in config.
func (b *Buffer) Dropped() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// SyncedPruned returns receipts dropped this session as already-synced
// prefix housekeeping — uploaded, not lost.
func (b *Buffer) SyncedPruned() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.prunedSynced
}

// TornTails reports torn-tail repairs observed at Open.
func (b *Buffer) TornTails() int {
	return b.tornTails
}

// Close releases the session lock and the file. Safe to call twice.
func (b *Buffer) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	err := b.f.Close()
	b.releaseLock()
	return err
}

func (b *Buffer) releaseLock() {
	if b.lock != nil {
		syscall.Flock(int(b.lock.Fd()), syscall.LOCK_UN)
		b.lock.Close()
		b.lock = nil
	}
}

// NewReceiptID mints rcpt_<16 hex>; NewChainID mints chn_<16 hex>.
func NewReceiptID() string { return "rcpt_" + randomHex8() }

func NewChainID() string { return "chn_" + randomHex8() }

func randomHex8() string {
	var b [8]byte
	if _, err := crand.Read(b[:]); err != nil {
		// Entropy failure is effectively unrecoverable; ids must stay
		// unique, so panic loudly rather than mint duplicates.
		panic(fmt.Errorf("receipt id entropy: %w", err))
	}
	return hex.EncodeToString(b[:])
}

func max64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}
