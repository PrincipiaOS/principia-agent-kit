package receipts

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// Snapshot is a read-only view of the buffer for `status` (§6.5). Readers
// never take the session lock — a concurrent writer can at worst leave a
// torn trailing line, which the scan tolerates and reports.
type Snapshot struct {
	// Count is the number of parseable receipt lines.
	Count int
	// Bytes is the file size observed.
	Bytes int64
	// TornTail reports a torn trailing line observed at scan time.
	TornTail bool
	// Unsynced is the number of receipts above the watermark cursor.
	Unsynced int
	// QuotaBlocks counts receipts carrying code quota_exceeded — the
	// honest quota surface until the backend exposes usage (ledger R10).
	QuotaBlocks int
	// DroppedFromConfig is the persisted dropped counter (rotation
	// overflow + failed appends across all sessions).
	DroppedFromConfig uint64
	// LastPolicy is the pinned policy as the server last stamped it —
	// learned from receipts, the only local policy surface (§6.5).
	LastPolicyVersion string
	LastPolicyDigest  string
	// LastSeq is the newest receipt's seq (0 when empty).
	LastSeq uint64
	// Tail keeps the newest `tailN` receipts for coverage.
	Tail []Record
}

// Scan reads the buffer for reporting. A torn trailing line is tolerated
// and reported; mid-file structural corruption is surfaced as an error —
// status renders it calmly rather than pretending the ledger is healthy.
func Scan(path string, watermark uint64, droppedFromConfig uint64, tailN int) (*Snapshot, error) {
	raw, err := os.ReadFile(path)
	info := &Snapshot{DroppedFromConfig: droppedFromConfig, Tail: []Record{}}
	if err != nil {
		if os.IsNotExist(err) {
			return info, nil
		}
		return nil, fmt.Errorf("read receipts buffer: %w", err)
	}
	info.Bytes = int64(len(raw))

	var pos int
	for pos < len(raw) {
		nl := bytes.IndexByte(raw[pos:], '\n')
		if nl == -1 {
			info.TornTail = true
			break
		}
		line := raw[pos : pos+nl]
		pos += nl + 1
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fmt.Errorf("receipts buffer corrupt at byte %d: %w", pos-nl-1, err)
		}
		info.Count++
		info.LastSeq = rec.Seq
		if rec.Seq > watermark {
			info.Unsynced++
		}
		if rec.Code == CodeQuotaExceeded {
			info.QuotaBlocks++
		}
		if rec.PolicyVersion != "" || rec.PolicyDigest != "" {
			info.LastPolicyVersion = rec.PolicyVersion
			info.LastPolicyDigest = rec.PolicyDigest
		}
		info.Tail = append(info.Tail, rec)
		if len(info.Tail) > tailN {
			copy(info.Tail, info.Tail[1:])
			info.Tail = info.Tail[:tailN]
		}
	}
	return info, nil
}

// VerifyFile recomputes every receipt hash and checks chain linkage —
// the offline tamper-evidence check (the hot path verifies structure only).
// A rotated buffer starts at the earliest kept record; its prev_hash
// references dropped history, which is accepted for the first record only
// (mirroring checkLink's shapes).
func VerifyFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read receipts buffer: %w", err)
	}
	var prev *Record
	pos := 0
	for pos < len(raw) {
		nl := bytes.IndexByte(raw[pos:], '\n')
		if nl == -1 {
			return fmt.Errorf("torn trailing line at byte %d", pos)
		}
		line := raw[pos : pos+nl]
		pos += nl + 1
		var rec Record
		if err := json.Unmarshal(line, &rec); err != nil {
			return fmt.Errorf("unparseable receipt line at byte %d: %w", pos-nl-1, err)
		}
		if prev == nil {
			if rec.Seq == 0 || len(rec.PrevHash) != 64 {
				return fmt.Errorf("receipt seq %d is not a well-formed chain root", rec.Seq)
			}
		} else {
			if rec.Seq != prev.Seq+1 {
				return fmt.Errorf("receipt seq %d out of order (want %d)", rec.Seq, prev.Seq+1)
			}
			if rec.PrevHash != prev.Hash {
				return fmt.Errorf("receipt seq %d prev_hash does not link the chain", rec.Seq)
			}
		}
		digest, err := hashRecordJSON(line)
		if err != nil {
			return fmt.Errorf("receipt seq %d does not canonicalize: %w", rec.Seq, err)
		}
		if digest != rec.Hash {
			return fmt.Errorf("receipt seq %d hash mismatch (content altered or hash drift)", rec.Seq)
		}
		prev = &rec
	}
	return nil
}
