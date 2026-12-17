package receipts

// Record is one decision receipt (docs/cli-design.md §7): the exgress
// Record schema with the hook-spec v0.2 renames (`identity.organization`,
// `policy_digest`) and this CLI's additive fields (`outcome`) and failure
// codes. Field names on the wire stay exgress-compatible — the backend's
// receipt ingest (`from_receipt_line`) parses `receipt_id`, `time`,
// `identity.agent`/`session`, `tool`, `arguments` — and the §4.6 ingest
// extension persists the verdict fields.
//
// Fields must never be removed or repurposed; additive changes only
// (receipts are evidence).
type Record struct {
	RecordType string `json:"type"`
	ChainID    string `json:"chain_id"`
	Seq        uint64 `json:"seq"`
	Attempt    uint64 `json:"attempt,omitempty"`
	PrevHash   string `json:"prev_hash"`
	Hash       string `json:"hash,omitempty"`
	ReceiptID  string `json:"receipt_id"`
	Time       string `json:"time"` // RFC3339 UTC wall clock (§7: client-authored time is the individual-plane gateway contract)

	Identity Identity `json:"identity"`

	RequestDigest string         `json:"request_digest"`
	Method        string         `json:"method"`
	Host          string         `json:"host"`
	Path          string         `json:"path"`
	Tool          string         `json:"tool,omitempty"`
	Arguments     map[string]any `json:"arguments,omitempty"`

	Verdict          string `json:"verdict"`
	Code             string `json:"code"`
	Rule             string `json:"rule,omitempty"`
	Reason           string `json:"reason,omitempty"`
	CorrectiveAction string `json:"corrective_action,omitempty"`
	PolicyVersion    string `json:"policy_version,omitempty"`
	PolicyDigest     string `json:"policy_digest,omitempty"`

	// Outcome is the D1 coverage substrate: "pass" / "not-applicable" from
	// the additive allow-response field. Absent on denies and when the
	// server pre-dates D1.
	Outcome string `json:"outcome,omitempty"`

	// Shadow marks a shadow-mode receipt: never leaves the machine until an
	// org exists to ingest it into, and then only via consented sync.
	Shadow bool `json:"shadow"`

	LatencyMS float64 `json:"latency_ms"`
	// UpstreamStatus is always zero in v0.1 — the CLI never proxies the
	// call; the field exists so the shared Record schema stays intact.
	UpstreamStatus int `json:"upstream_status,omitempty"`
}

// Identity is the receipt-side identity block — v0.2 vocabulary
// (`organization`, not exgress v0.1's `account`).
type Identity struct {
	Vendor       string         `json:"vendor"`
	Organization string         `json:"organization"`
	Agent        string         `json:"agent"`
	Session      string         `json:"session"`
	Claims       map[string]any `json:"claims,omitempty"`
}

// Receipt `code` values. `ok` and `policy_violation` follow exgress; the
// rest are the failure codes this CLI adds (§7) plus the two check-adapter
// contract codes noted in §14 (malformed_input, internal).
const (
	CodeOK                 = "ok"
	CodePolicyViolation    = "policy_violation"
	CodeShadow             = "shadow"
	CodeNotConfigured      = "not_configured"
	CodeEvaluatorUnavail   = "evaluator_unavailable"
	CodeQuotaExceeded      = "quota_exceeded"
	CodeExtractionFailed   = "extraction_failed"
	CodeMalformedHookInput = "malformed_input"
	CodeInternal           = "internal"
)
