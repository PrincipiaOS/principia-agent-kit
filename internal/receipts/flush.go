package receipts

import (
	"bytes"
	"fmt"
	"os"
)

// Uploader is the sync transport: POST the batch to the control plane's
// traffic-samples endpoint with the cpk_ bearer (§5.3). The manual `sync`
// command wires the HTTP client and consent flow around Flush; the core
// lives here so the watermark contract is testable without the backend
// (§4.5/§4.6 are pending increments).
type Uploader interface {
	Upload(records []*Record) error
}

// FlushResult reports what a flush did.
type FlushResult struct {
	// Uploaded is the number of receipts a successful batch carried.
	Uploaded int
	// Watermark is the advanced sync cursor (contiguous through the last
	// successful batch).
	Watermark uint64
	// Remaining is the unsynced count after the flush.
	Remaining int
}

// Flush uploads unsynced receipts (seq > watermark) in order, batch by
// batch, advancing the watermark only after each successful batch (FR-A7:
// an unreachable backend never loses a receipt; the watermark stays a
// contiguous prefix of the chain). The first failure stops the flush; the
// caller renders it calmly and the data is retained for the next run.
func Flush(b *Buffer, up Uploader, batchSize int) (FlushResult, error) {
	if batchSize <= 0 {
		batchSize = 100
	}
	var res FlushResult
	for {
		unsynced := unsyncedRecords(b)
		if len(unsynced) == 0 {
			break
		}
		batch := unsynced
		if len(batch) > batchSize {
			batch = batch[:batchSize]
		}
		if err := up.Upload(batch); err != nil {
			res.Remaining = len(unsynced)
			res.Watermark = b.Watermark()
			return res, fmt.Errorf("sync: upload stopped with %d receipts retained (watermark untouched): %w", len(unsynced), err)
		}
		res.Uploaded += len(batch)
		res.Watermark = b.MarkSynced(batch[len(batch)-1].Seq)
	}
	res.Remaining = 0
	res.Watermark = b.Watermark()
	return res, nil
}

// unsyncedRecords re-reads the buffer tail above the watermark. Sync is a
// manual command in M1, so the O(file) read is fine.
func unsyncedRecords(b *Buffer) []*Record {
	b.mu.Lock()
	defer b.mu.Unlock()
	wm := b.watermark
	var out []*Record
	raw, err := os.ReadFile(b.path)
	if err != nil || len(raw) == 0 {
		return out
	}
	pos := 0
	for pos < len(raw) {
		nl := bytes.IndexByte(raw[pos:], '\n')
		if nl == -1 {
			break // torn tail — never uploaded
		}
		line := raw[pos : pos+nl]
		pos += nl + 1
		rec, err := parseLine(line)
		if err != nil {
			break // structural corruption: fail safe, upload nothing past it
		}
		if rec.Seq > wm {
			out = append(out, rec)
		}
	}
	return out
}
