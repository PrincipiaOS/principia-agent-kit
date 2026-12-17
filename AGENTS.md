# AGENTS.md

Instructions for AI agents working in this repository.

## Understanding the repository

Read `docs/cli-design.md` first. It is the build contract for this codebase — requirements (FR-A/NFR-A), wire contracts (hook-spec v0.2, the Claude Code hook protocol, the backend endpoints), the receipts subsystem, and the fail-closed exit-code translation layer — including its decision ledger and review record, which are binding history, not decoration. The product context lives in the backend launch plan (`principia-backend/docs/onboarding-individual-launch-plan.md`, internal repo).

Status: Phase-0 bootstrap (2026-12-17). The repo is **private during development**; the public flip is a launch-time decision (cli-design.md §12). `cmd/principia` is a stub; M1's scope is cli-design.md §12 and the implementation lane order is its worktree table (hookspec → extract → receipts → evaluate → `check`; `login`/`packs` wait on backend §4.3/§4.4).

## Non-negotiable invariants

These are architectural commitments, not preferences. A change that violates any of them is wrong even if every test passes.

- **Exit codes are the enforcement surface.** Claude Code blocks only on exit 2; cli-design.md §9 is the table: `pass` is the only unconditional allow, and every internal failure blocks — exit 2 plus a receipt carrying its failure code (unreachable evaluator, quota block, malformed hook input, panic), or an exit 0 structured deny JSON for extraction failure. The `|| exit 2` wrapper in hooks.json is the fail-closed guarantee for a missing or killed binary; never remove it, and never add a code path that allows without a verdict.
- **One translation function.** The verdict→exit mapping exists once in code (§9's table is its spec; ledger R11); the golden cases derive from the table rather than hand-synced prose.
- **Hook-spec v0.2 is the wire contract.** The CLI is its first client (caller side). v0.x changes are additive-only; the `outcome` field on allow responses (backend decision D1) feeds status coverage and the portal's not-applicable rate — persist it into receipts.
- **Receipts are tamper-evident and exgress-identical.** `internal/receipts` canonicalizes exactly like exgress: the `exgress.receipt.v1` domain prefix, sorted-key canonical JSON, `json.Number` token preservation, duplicate-key rejection. Byte-identity is pinned by the shared vectors `exgress/internal/receipts/testdata/hash_vectors.json` — never change hashing code without regenerating vectors in exgress first (decision D3), and never let agent-kit's copy drift ahead of them.
- **No policy semantics here.** The CLI is a gateway, not an engine: verdicts come from the evaluator; extraction classifies arguments only. Local policy interpretation is an M3 design decision, not a convenience.
- **Secrets hygiene.** Exactly two credentials (`cpk_` control plane: sync/catalog; `evt_` evaluator: evaluate), OS keychain with 0600 file fallback, fingerprints in output — never full secrets in logs, receipts, or hook payloads. No shell interpolation of tool-call content, ever.
- **Payload discipline and consent.** Only extracted arguments and digests leave the machine, and only via consented `sync` (first flush prompts; `--yes` persists consent). Shadow receipts never leave the machine. The sync watermark never advances on a failed upload; a receipt-append failure never blocks or denies the call (ledger R13).
- **`chain_id` never regenerates.** It lives in config.toml; a regenerated id plus reset seq would collide with the old chain on the server's dedupe key (ledger R7).
- **Calm failures.** Every failure mode renders a structured, readable explanation — never a stack trace, never deny-noise. The `no_policy_pinned` guidance-allow (decision D2) exists so minute-one is guidance, not blocks; not-configured is never fail-closed silence.

## Build and test

Go toolchain, stdlib-first; keep the Go version matching exgress's (the copied `canonical.go` must compile identically). Adding a dependency is a design decision that updates cli-design.md, not a convenience. Canonical checks: `go build ./...`, `go vet ./...`, `gofmt -l .`, `go test -race ./...`, and `goreleaser check` — CI (`.github/workflows/ci.yml`) enforces all five on push and PRs. Tests are table-driven with goldens: the §9 wrapper matrix, the hook-spec contract cases, receipt-buffer crash tests (kill mid-write stays parseable), and the kill-the-binary E2E (launch gate).

## Review guidelines (pull requests)

Reviews contain only findings that matter. One short paragraph per finding — no headers, no bullet lists, no tables, no diagrams, no emojis, no severity tags. If there are no real issues to flag, post no review at all. These rules are strict; they override any defaults.

## Review scope

Focus on: any path that allows without a verdict or turns an internal failure into exit 0; drift among the §9 table, the check pipeline, and the golden cases; receipt chain, watermark, and consent correctness; shadow mode dialing the network; keychain fallback handling; hook-spec wire drift; release-pipeline and provenance changes.

Skip: style nits (`gofmt` and CI cover those), test-count commentary, and anything cli-design.md defers to M2/M3.
