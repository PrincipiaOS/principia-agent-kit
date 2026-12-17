package receipts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// Golden hash vectors — the shared contract with exgress (decision D3).
// The identical file lives in exgress internal/receipts/testdata; it pins
// byte-for-byte: the `exgress.receipt.v1` domain prefix, sorted-key
// canonical JSON, json.Number token preservation, `hash`-field exclusion,
// and the strict decoder's rejections. This suite is VERIFY-ONLY — there
// is deliberately no -update flag here. Vectors are regenerated in EXGRESS
// first on any schema or canonicalization change, then re-copied; letting
// this side regenerate would start the D3 drift the vectors exist to
// prevent.

type hashVector struct {
	Name       string `json:"name"`
	RecordJSON string `json:"record_json"`
	Canonical  string `json:"canonical"`
	Hash       string `json:"hash"`
	Rejects    bool   `json:"rejects"`
}

const goldenVectorCount = 11

func TestGoldenHashVectorsSharedFile(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "hash_vectors.json"))
	if err != nil {
		t.Fatalf("read shared vectors: %v", err)
	}
	var vectors []hashVector
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("parse vectors: %v", err)
	}
	if len(vectors) != goldenVectorCount {
		t.Fatalf("vector count %d != %d — the shared file changed; re-copy from exgress internal/receipts/testdata", len(vectors), goldenVectorCount)
	}
	for _, v := range vectors {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			got, err := hashRecordJSON([]byte(v.RecordJSON))
			if v.Rejects {
				if err == nil {
					t.Fatalf("expected the strict decoder to reject this input, got digest %s", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("hashRecordJSON: %v", err)
			}
			// The stored canonical bytes are the hashed bytes: their SHA-256
			// must equal the stored digest — independent of this package.
			sum := sha256.Sum256([]byte(v.Canonical))
			if hex.EncodeToString(sum[:]) != v.Hash {
				t.Errorf("stored canonical bytes do not hash to the stored digest")
			}
			if got != v.Hash {
				t.Errorf("canonicalization drifted from the shared vectors\nwant: %s\n got: %s", v.Hash, got)
			}
		})
	}
}

// The domain prefix is part of the byte-identity contract; a rename here
// would silently diverge agent-kit's chain from exgress's.
func TestRecordHashDomainUnchanged(t *testing.T) {
	if recordHashDomain != "exgress.receipt.v1\n" {
		t.Fatalf("recordHashDomain drifted: %q — the shared vectors and exgress pin this string", recordHashDomain)
	}
	if GenesisHash != "0000000000000000000000000000000000000000000000000000000000000000" {
		t.Fatalf("GenesisHash drifted: %q", GenesisHash)
	}
}
