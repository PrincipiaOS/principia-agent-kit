package hookspec

// Golden contract cases — the hook-spec contract set (data-plane design
// §10, reproduced verbatim in cli-design.md §11.1) plus the decision-D1
// outcome assertions. They are data on purpose: the parse assertions run
// here, and evaluate's §9-mapping tests consume the very same bodies, so
// the wire contract and the exit-code table cannot drift apart (ledger
// R11's single-source rule).

// ContractCase is one wire-level golden case.
type ContractCase struct {
	// Name pins the case to its §11.1 row.
	Name string
	// Body is the raw 200 response body, byte-exact from the design doc.
	Body []byte
	// WantParseErr marks bodies the strict parse must reject (garbage,
	// unknown verdict) — the fail-closed row of the failure table.
	WantParseErr bool
	// WantVerdict / WantOutcome / WantRule assert the decoded fields.
	// WantOutcome asserts D1: `pass` / `not-applicable` on allows, absent
	// on denies, tolerated-absent on pre-D1 servers. WantNeedsInput asserts
	// the pack-declared extraction hook (needs_input rides an
	// unresolved-input deny only).
	WantVerdict    string
	WantOutcome    string
	WantRule       string
	WantNeedsInput []string
}

// ContractCases is the shared golden set.
func ContractCases() []ContractCase {
	return []ContractCase{
		{
			Name:        "allow_pass_outcome",
			Body:        []byte(`{"verdict":"allow","outcome":"pass","policy_version":"refund-policy-v3","policy_digest":"sha256:abc"}`),
			WantVerdict: VerdictAllow,
			WantOutcome: OutcomePass,
		},
		{
			Name:        "allow_not_applicable_outcome",
			Body:        []byte(`{"verdict":"allow","outcome":"not-applicable","policy_version":"refund-policy-v3","policy_digest":"sha256:abc"}`),
			WantVerdict: VerdictAllow,
			WantOutcome: OutcomeNotApplicable,
		},
		{
			// Pre-D1 server: outcome absent. Additive-field tolerance means
			// this still parses; coverage counts it decided (conservative).
			Name:        "allow_without_outcome",
			Body:        []byte(`{"verdict":"allow","policy_version":"refund-policy-v3","policy_digest":"sha256:…"}`),
			WantVerdict: VerdictAllow,
			WantOutcome: "",
		},
		{
			Name:        "deny_with_corrective_action",
			Body:        []byte(`{"verdict":"deny","rule":"refund.per_call_limit.tier2","reason":"Refund of 12000.00 exceeds the per-call limit of 5000.00 for this agent.","corrective_action":"Retry with amount <= 5000.00, or route to tier-1 approval.","policy_version":"refund-policy-v3","policy_digest":"sha256:…"}`),
			WantVerdict: VerdictDeny,
			WantOutcome: "",
			WantRule:    "refund.per_call_limit.tier2",
		},
		{
			// Indeterminate surfaced as a policy denial (§5.1 third example).
			Name:        "deny_indeterminate_structured",
			Body:        []byte(`{"verdict":"deny","rule":"refund.per_call_limit.tier2","reason":"unresolved-input: amount could not be resolved to a bounded concept","corrective_action":"Retry with an explicit numeric amount.","policy_version":"refund-policy-v3","policy_digest":"sha256:…"}`),
			WantVerdict: VerdictDeny,
			WantOutcome: "",
			WantRule:    "refund.per_call_limit.tier2",
		},
		{
			// Policy-set-declared extraction: the same unresolved-input
			// deny, now naming the paths the pinned policy set binds so the
			// CLI can re-ship them from the raw tool input. Additive field
			// — the body above (no needs_input) must parse identically on
			// old CLIs.
			Name:           "deny_needs_input_declared_paths",
			Body:           []byte(`{"verdict":"deny","rule":"unresolved-input","reason":"unresolved-input: the call could not be resolved against the policy","needs_input":["arguments.recipient_email"],"policy_version":"email-guard-v1","policy_digest":"sha256:def"}`),
			WantVerdict:    VerdictDeny,
			WantOutcome:    "",
			WantRule:       "unresolved-input",
			WantNeedsInput: []string{"arguments.recipient_email"},
		},
		{
			// Decision D2: the evaluator's tenant-state denial — policy
			// fields null on the wire (omitted here) — is the guidance-allow
			// branch in the CLI, never deny-noise.
			Name:        "deny_no_policy_pinned",
			Body:        []byte(`{"verdict":"deny","rule":"no_policy_pinned"}`),
			WantVerdict: VerdictDeny,
			WantOutcome: "",
			WantRule:    NoPolicyRule,
		},
		{
			Name:         "parse_error_unknown_verdict",
			Body:         []byte(`{"verdict":"block"}`),
			WantParseErr: true,
		},
		{
			Name:         "parse_error_garbage_body",
			Body:         []byte(`<html>502 Bad Gateway</html>`),
			WantParseErr: true,
		},
	}
}
