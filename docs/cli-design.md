# principia CLI (agent-kit) — Requirements & Design

*Status: draft 2026-12-17. Implements the CLI workstream of the backend launch plan (`principia-backend/docs/onboarding-individual-launch-plan.md`, internal repo — §5, §5.1, §6; backend increments §4.2–§4.6). The wire contract is hook-spec v0.2 (`exgress/docs/hook-spec.md`; the v0.2 renames and wire examples live in the backend data-plane design §6.3/§8.1 and are reproduced here verbatim) — this repo is its **first client**. Requirement IDs use the `FR-A` prefix, disjoint from `FR-C`/`FR-D`/`FR-I`. Deviations from the launch plan or the data-plane design are pre-registered in §4.1 before build and confirmed in §14 after.*

## §1 Goal and role

The CLI (`principia`, Go) **takes the exgress gateway's role for individuals**: extract identity/request/arguments from an agent's tool call, call the evaluator (`POST /v1/evaluate`), render the verdict as a Claude Code hook result, and emit a receipt to a local ledger that syncs to the portal. It is the enforcement seam for the Claude Code plugin door (M1) and, later, the `run --` and MCP-gateway doors (M2) — three doors, one codebase (launch plan §1 sequencing decision, 2026-12-16).

Non-goals (M1): no local policy engine (M3, launch plan §10), no MCP proxy (`mcp serve`, M2), no `run --` (M2, demand-gated), no daemon (M2, demand-gated), no exgress code reuse — agent-kit shares the receipt Record schema with exgress and nothing else (launch plan §2).

## §2 Repo layout

```
principia-agent-kit/
├── .claude-plugin/marketplace.json   # marketplace = the repo (launch plan §6)
├── plugin/                           # the Claude Code plugin (§8 here)
│   ├── hooks/hooks.json
│   └── commands/{status,packs,sync}.md
├── cmd/principia/main.go             # single binary; subcommands per §6
├── internal/
│   ├── cli/            # command wiring
│   ├── hookspec/       # hook-spec v0.2 wire types + golden contract cases (§5.1 here)
│   ├── extract/        # per-tool argument extraction (§4.1 delta 5) — domain types in, hook-stdin parsing lives in the check adapter (ledger R12)
│   ├── evaluate/       # /v1/evaluate client (evt_ bearer), verdict mapping
│   ├── receipts/       # JSONL buffer, canonical hashing, chain, sync
│   ├── pairing/        # device pairing client (§6.3 here)
│   ├── packs/          # catalog + pin client (§6.4 here)
│   ├── config/         # config.toml load/validate
│   ├── secrets/        # OS keychain, file fallback 0600
│   └── shadow/         # unauthenticated shadow mode
├── docs/
├── bench/              # hook-latency harness (§13 here)
└── .goreleaser.yaml    # GoReleaser + SLSA; template: exgress release machinery
```

Binary name: `principia`. Language: Go (static binary — hooks execute a binary; distribution via GitHub Releases with SLSA provenance + Homebrew tap `principiaos/tap`; **provenance attestation is a launch gate, not polish** — launch plan §5.1/§9).

## §3 Requirements

### 3.1 Functional

| ID | Requirement | Source |
|---|---|---|
| FR-A1 | `principia check`: stdin hook JSON → extraction → `POST /v1/evaluate` → verdict rendered per the Claude Code hook protocol; exit codes per §9 here (launch plan §5.1) | §5 |
| FR-A2 | `principia login`: device pairing — request code, wait for portal claim, receive `cpk_` + `evt_` secrets once, store in OS keychain (launch plan §4.4) | §4.4 |
| FR-A3 | `principia packs list` / `packs pin <name>`: catalog read + content-addressed pin (launch plan §4.3) | §4.3 |
| FR-A4 | `principia sync`: flush the receipt buffer to `POST /api/v1/traffic-samples`; first flush shows the consent line (launch plan §4.6, §8 step 6) | §4.6 |
| FR-A5 | `principia status`: org, pinned policy version+digest, quota remaining, buffer size, **coverage** (% of recent calls not-applicable vs decided) | §5 |
| FR-A6 | Shadow mode: unauthenticated `check` emits shadow receipts (`code: "shadow"`), never blocks, arguments never leave the machine | §6 |
| FR-A7 | Receipts are `receipt`-type records: exgress Record schema + the verdict fields; local JSONL buffer that never loses a receipt on backend failure | §4.6, §3 |
| FR-A8 | Claude Code plugin in this repo: PreToolUse hooks, slash commands, not-configured-as-guidance (launch plan §6) | §6 |
| FR-A9 | (M2) `principia mcp serve` — stdio MCP gateway, proxy mode per launch plan §7 | §7 |
| FR-A10 | (M2, demand-gated) `principia run -- <cmd>`; `principia daemon` if the process tax matters (launch plan §5, §13) | §5, §13 |

### 3.2 Non-functional

| ID | Requirement | Source |
|---|---|---|
| NFR-A1 | **Fail-closed, translated correctly.** The internal fail-closed promise is only as strong as the exit-code translation layer (§9 here) — every internal failure blocks via exit 2; `pass` is the only unconditional allow | §5.1 |
| NFR-A2 | **Zero secrets beyond the two minted keys.** `cpk_` authorizes sync + catalog only; `evt_` authorizes evaluate only; the CLI never handles user or third-party credentials (zero-secret by construction) | §9 |
| NFR-A3 | **No policy state on disk in M1** (consistent with the data plane's "database, not disk"). The receipt buffer is *telemetry*, not policy state — the one permitted local file besides config | §5.1 |
| NFR-A4 | **Payload discipline (hook-spec inherited):** tool-call content is only extracted arguments + digests, never raw bodies beyond what extraction requires; shadow mode keeps everything local | NFR-D8 |
| NFR-A5 | Hook latency: process spawn + TCP+TLS + RTT per call against a server p99 ≤ 100 ms (NFR-D1). Client budgets in §4.1 delta 6; the daemon is the M2 exit | §13 |
| NFR-A6 | Calm failure surfaces: every failure mode renders a structured, readable explanation — never a stack trace, never deny-noise (same principle as the webapp outcome cards) | §8 |
| NFR-A7 | SLSA-attested release + clean uninstall; the plugin requests nothing ambient: one binary per hook, no shell interpolation of tool-call content | §9 |

## §4 Architecture

```
Claude Code ──PreToolUse hook──▶ `principia check`
                                    │ 1. parse hook stdin (tool_name, tool_input, session)
                                    │ 2. extract arguments per tool (§4.1 delta 5)
                                    │ 3. POST /v1/evaluate (evt_ bearer)   ← authenticated
                                    │    or shadow verdict (no network)    ← unauthenticated
                                    │ 4. append receipt to JSONL buffer (always, every path)
                                    └─ 5. render verdict: exit 0 + JSON | exit 2 + stderr (§9)
                                                           │
                                       `principia sync` ── batched POST /api/v1/traffic-samples ──▶ control plane ──▶ portal ledger
```

Process-per-call in M1. No long-running process, no local cache of policies, no state beyond config + keychain + the receipt buffer. Every `check` pays TCP+TLS setup; that is the named cost of not shipping the local engine (M3) — measured in beta, exited via the daemon option (M2) or the M3 engine.

### 4.1 Pre-registered deltas (decisions now, not at implementation)

1. **New gateway implementation, not an exgress extension** — launch plan §2 already decided the repo split; re-stated here: the only shared artifact with exgress is the receipt Record schema (§7 here) and the hook-spec contract cases.
2. **Receipt Record schema shared; signing not carried in M1.** exgress optionally signs batches with Ed25519. The CLI does local canonical hashing (tamper-evidence, §7 here) but no signing in M1 — there is no local key-custody story for a personal machine, and receipts sync to the portal immediately. Signing returns only if a use case demands offline verifiability.
3. **Coverage derives from the receipt buffer tail** — no separate state file. `status` reads the last N buffered receipts and reports decided vs not-applicable, using the additive `outcome` field on allow responses (decision D1: the eval service stamps `outcome: "pass" | "not-applicable"`; without it the two are byte-identical — see ledger R1). (NFR-A3 keeps disk to config + buffer; this keeps it true.)
4. **Claude Code hook JSON schema is pinned at build time against the live hooks docs.** The plan names `permissionDecision`; this doc writes the `hookSpecificOutput` envelope (§9 here). If the live schema differs at build time, the JSON envelope adapts — the **exit codes never do** (exit 2 stderr is the fallback that works under any schema drift).
5. **Extraction is built-in per tool, not config** (exgress's mapping-pin mechanism becomes a static table for the plugin flow):

| Claude Code tool | request.tool | arguments extracted | Notes |
|---|---|---|---|
| `Write`, `Edit` | `Write` / `Edit` | `{"path": "<absolute file_path>"}` | what `path-guard` bounds; `file_path` resolved against the hook's `cwd` before sending (relative paths occur; packs bind absolute roots — ledger R14); extraction failure → structured deny `extraction_failed` (fail-closed before the hook is called — hook-spec rule) |
| `WebFetch` | `WebFetch` | `{"url": "<url>", "host": "<host>"}` | what `egress-guard` bounds; host extracted CLI-side (launch plan §4.3) |
| `Bash` | `Bash` | `{}` (unclassified) | **Not classified in v0.1** — free-form commands are not parsed; stated as the packs' coverage boundary, not a bug (launch plan §4.3). Still receipted, still evaluated (not-applicable → allow), visible in coverage |
| `^mcp__*` | full tool name (`mcp__server__tool`) | tool_input passed through verbatim | packs rarely bind; the honest outcome is not-applicable + coverage visibility. Per-server extraction config arrives with `mcp serve` (M2) |

`request.method` constants per row (schema-required non-empty string, `app/eval/schemas.py:52`; the engine never matches on it): `WRITE`, `EDIT`, `FETCH`, `EXEC` (Bash; also OpenClaw `exec` — same unclassified shape), `MCP` (pass-through), `TOOL` (any other OpenClaw tool: unclassified-but-evaluated, because OpenClaw's matcher-free hook would otherwise deny 100% of unrowed calls — docs/openclaw-phase-b.md §4.3) — ledger R4.

6. **Evaluate client budgets:** connect timeout 2 s, overall 5 s, both config-adjustable — inside the ~10 s hook timeout with headroom for rendering. The default mirrors "fail fast on an unreachable evaluator" rather than exgress's 250 ms LAN default, because individuals hop the public internet.
7. **Buffer caps:** the JSONL buffer rotates at 16 MiB — synced records drop first (watermark-bounded); if unsynced records alone exceed the cap, drop-oldest **unsynced** with a loud dropped counter in `status`. That is the single bounded-disk exception to FR-A7's never-loses-a-receipt promise, stated rather than implied (ledger R8). A persona that never syncs cannot fill a disk.
8. **Consent:** first `sync` prompts interactively ("sync will upload N buffered calls"); `--yes` for scripting; the consent state persists in config.toml.
9. **Identity mapping:** `identity.vendor: "principia-cli"`, `identity.agent: "claude-code"` (default; `check --agent <slug>` / `PRINCIPIA_AGENT` overrides it for other hosts — OpenClaw sends `openclaw`), `identity.session: <host session id>`, `identity.organization` = the org id learned at pairing (informational — tenancy is server-authoritative from the `evt_` token, FR-D2; the CLI never *asserts* tenancy). The OpenClaw adapter adds an optional `identity.claims["trigger"]` (user/cron/heartbeat/memory; unknown values are dropped, never blocked).
10. **`business_unit_id` is fixed to `"personal"` and sent on every evaluate** — the launch plan §4.3 convention that keeps unscoped packs from silently enforcing nothing. Not configurable in v0.1.

## §5 Wire contracts

### 5.1 hook-spec v0.2 — `POST /v1/evaluate` (verbatim contract, data-plane §8.1)

Auth: `Authorization: Bearer evt_<24hex>_<64hex>`. Base URL default `https://eval.principiaos.com` (staging variant via config).

```json
// REQUEST (CLI → evaluator; hook-spec v0.2)
{ "identity": { "vendor": "vercel", "organization": "team_123", "agent": "payments-agent",
                "session": "proj_1/sbx_abc",
                "claims": { "team_id": "team_123", "project_id": "proj_1", "sandbox_id": "sbx_abc" } },
  "request": { "method": "POST", "host": "api.stripe.com", "path": "/v1/refunds",
               "query": "", "body_sha256": "…", "body_size": 58, "digest": "…",
               "tool": "stripe.create_refund" },
  "arguments": { "amount": 12000.0 } }
```

```json
// RESPONSE — deny with corrective action (200 OK)
{ "verdict": "deny",
  "rule": "refund.per_call_limit.tier2",
  "reason": "Refund of 12000.00 exceeds the per-call limit of 5000.00 for this agent.",
  "corrective_action": "Retry with amount <= 5000.00, or route to tier-1 approval.",
  "policy_version": "refund-policy-v3",
  "policy_digest": "sha256:…" }

// RESPONSE — allow (200 OK)
{ "verdict": "allow", "policy_version": "refund-policy-v3", "policy_digest": "sha256:…" }

// RESPONSE — indeterminate surfaced as a policy denial (200 OK)
{ "verdict": "deny", "rule": "refund.per_call_limit.tier2",
  "reason": "unresolved-input: amount could not be resolved to a bounded concept",
  "corrective_action": "Retry with an explicit numeric amount.",
  "policy_version": "refund-policy-v3", "policy_digest": "sha256:…" }
```

Allow responses may additionally carry the additive field `outcome: "pass" | "not-applicable"` (decision D1, ledger R1 — pre-GA v0.x permits additive fields; the CLI persists it into receipts as the coverage substrate; existing clients ignore unknown fields).

Error responses: `401` unauthorized · `422` malformed body · `429` `quota_exceeded` (structured body — launch plan §4.5) · `500` service fault. **All of them are receipts, not exceptions** (§7 here): the CLI renders them fail-closed per §9 and appends a receipt with the failure `code`.

Verdict handling per hook-spec failure semantics: non-200, garbage body, unknown `verdict`, transport error, timeout → `evaluator_unavailable` deny. There is no fail-open mode anywhere.

The CLI request fills: `identity` per delta 9; `request.tool` = the Claude Code tool name; `request.method`/`host`/`path`/`digest` derived from the extraction (file tools: `host: "file"`, `path` = absolute path; WebFetch: host from URL); `arguments` per delta 5. The composite `digest` = SHA-256 over method/host/path/query/body-analogue — computed over the extracted representation, documented as the CLI's canonical request digest for the receipt chain.

### 5.2 Claude Code hook protocol (pinned at build; delta 4)

Input on stdin (PreToolUse): `session_id`, `tool_name`, `tool_input`, `tool_use_id`, `cwd`, `hook_event_name`. Output: exit 0 + decision JSON on stdout; exit 2 + explanation on stderr. The decision envelope this doc targets:

```json
{ "hookSpecificOutput": {
    "hookEventName": "PreToolUse",
    "permissionDecision": "allow",             // or "deny"
    "permissionDecisionReason": "…" } }         // deny: rule + reason + corrective action
```

Every hooks.json entry carries a ~10 s `timeout`; see §8 for the fail-closed wrapper that makes a missing/killed binary a block regardless of runtime semantics.

### 5.3 Control-plane endpoints the CLI consumes (built per launch plan §4.2–§4.6 — several not yet built; exact wire shapes settle with those builds, the CLI requirements below are pinned now)

| Endpoint | Auth | Used by | CLI requirement |
|---|---|---|---|
| `POST /api/v1/device-pairings` | none (IP rate-limited) | `login` | returns `{pairing_code, expires_at}`; codes 15 min, single-claim, ≥128 bits — settled 2026-12-17: 26 chars of Crockford-style base32 (digits + letters minus I/L/O/U — exactly 32 symbols, 130 bits), hyphen-grouped display, stripped server-side (launch plan §4.4 as amended; ledger R3 closed) |
| claim-status poll | none beyond code | `login` | CLI polls while waiting; **secrets return once, to the CLI**; hijacked pairing is a distinct loud terminal state |
| `POST /api/v1/device-pairings/{code}:claim` | WorkOS human session (portal-side) | portal | CLI never calls this — the human claims, the CLI polls |
| `GET /api/v1/packs/catalog` | `cpk_` | `packs list` | name, description, digest, rule summary, **coverage boundary** |
| `POST /api/v1/packs/catalog/{digest}:pin` | `cpk_` | `packs pin` | content-addressed copy into the caller's org |
| `POST /api/v1/traffic-samples` | `cpk_` | `sync` | must accept `receipt`-type records and **persist the receipt fields** (`verdict`, `rule`, `corrective_action`, `policy_version`, `policy_digest`) — today's `from_receipt_line` drops them; extending it is the backend's §4.6 increment |
| `429` on any of the above | — | all | structured `quota_exceeded` body → rendered as a calm block; buffered data retained and retried later |
| eval allow-response `outcome` field (D1/R1) | `evt_` | `check`, `status` coverage | **owed backend increment**: `app/eval/` stamps `outcome` on allow responses; spec doc + contract cases updated alongside §4.6 |

Sync is at-least-once (network retry); the server side must dedupe (key: chain_id + seq, or receipt id) — **to settle with the §4.6 build**, pre-registered as a CLI-side assumption here.

## §6 Command specs

```
principia login            # §6.1
principia packs list       # §6.2
principia packs pin <name> # §6.2
principia check            # §6.3 — stdin: hook JSON → verdict; exit codes per §9
principia sync             # §6.4 — flush receipt buffer; first flush shows the consent line
principia status           # §6.5 — org, pin, quota, buffer, coverage
principia run -- <cmd>     # M2, demand-gated
principia mcp serve        # M2 (launch plan §7)
```

### 6.1 `login`

1. `POST /api/v1/device-pairings` → render the pairing code + portal URL ("open this link, sign in, enter the code"), with the expiry countdown (15 min).
2. Poll the claim-status endpoint (bounded, ~2 s interval) until claimed / expired / hijacked.
3. On claim: receive `cpk_` + `evt_` secrets **once** → store both in the OS keychain (file fallback 0600, launch plan §4.4) → one cheap authenticated probe (`packs list` or status) to prove both credentials live → print the org name.
4. Terminal states are calm and distinct: `expired` (re-run login), `hijacked` (someone else claimed your code — loud, with the portal link to inspect), `quota`/network failures (retryable).

### 6.2 `packs`

`list` renders name, description, digest (short), rule summary, and the **coverage boundary** verbatim — the pack's honest statement of what it cannot see (e.g. path-guard: "classifies Write/Edit targets; free-form Bash commands are not classified"). `pin <name>` resolves the name → digest from the cached catalog response, then pins by digest. After pinning, enforcement is live on the **next** evaluate — propagation is a cache miss on the server (launch plan §4.1.1(2)), no operator, no restart; `status` reflects it from the next receipt's `policy_version`/`policy_digest`.

### 6.3 `check`

The hot path; reads hook JSON on stdin, never interactive. Order of operations (fail-closed at every step):

1. Parse stdin hook JSON → malformed input is **exit 2** (a hook contract violation is an internal failure, not an allow).
2. Extract arguments per delta 5 → extraction failure is a structured deny (`extraction_failed`) with receipt — hook-spec's "extraction failure fails closed before the hook is called."
3. No key configured → **shadow mode** (FR-A6): allow via exit 0, receipt `code: "shadow"`, zero network. If the plugin is installed but the CLI is unconfigured, the reason carries the one-line guidance ("run /principia:packs to pick a starter policy") — not-configured is guidance, never fail-closed silence (launch plan §6).
4. Keyed but no pack pinned (deny `rule: "no_policy_pinned"`) → **guidance allow** (decision D2, ledger R2): exit 0 allow JSON whose reason is the same one-line guidance, receipt `code: "not_configured"`; `status`/coverage surface the state; enforcement begins on the next call after `packs pin` (cache-miss propagation). Mirrors shadow's posture — nothing is enforced before a pin exists either way; the alternative is exactly the per-call deny-noise launch plan §6 forbids.
5. Authenticated + pinned: `POST /v1/evaluate` → map verdict per §9 → append receipt (§7) → emit.
6. `429 quota_exceeded` → exit 2 + stderr block + receipt `code: "quota_exceeded"`. Unreachable/timeout/5xx/garbage → exit 2 + receipt `code: "evaluator_unavailable"`.

### 6.4 `sync`

Flush the buffer: read unsynced receipts, batch-post to `POST /api/v1/traffic-samples` (`cpk_` bearer), advance the synced watermark only on success (fail-safe: unreachable backend never loses a receipt — FR-A7). First-ever flush shows the consent line (delta 8): "sync will upload N buffered calls" — shadow receipts observed pre-auth include arguments; consent at signup, not a silent backfill (launch plan §8 step 6). `429` → calm block, watermark untouched. Automatic post-batch sync is M2.

### 6.5 `status`

Renders: pairing state; org (name + id); pinned policy `policy_version` + `policy_digest` (learned from the last receipt — the server stamps them); quota — honest form: no backend surface exists to read it from (§4.5 M1 ships a rate limit, not usage reporting; ledger R10), so `status` reports `429s observed: N` and the literal "unknown" until a usage endpoint lands; buffer size (records, bytes, unsynced); **coverage** — % of the last N buffered calls not-applicable vs decided (delta 3), the silent-no-enforcement detector: an installed pack that decides nothing shows up here instead of pretending (launch plan §4.3, §5).

## §7 Receipts subsystem (FR-A7)

One JSONL file (delta 7 path: `~/.local/share/principia/receipts.jsonl`; config: `~/.config/principia/config.toml`). Records are `receipt`-type lines in the **exgress Record schema** (shared artifact; ARCHITECTURE.md "Schema" bullet) with the v0.2 rename and the failure codes this CLI adds:

| Field | Content |
|---|---|
| `type` | `"receipt"` |
| `chain_id` | machine-scoped chain id — generated at first run, **stored in config.toml, never regenerated** on rotation, buffer loss, or reinstall (a regenerated id + reset seq would collide with the old chain on the server's dedupe key; ledger R7) |
| `seq` / `attempt` | monotonic 1-based; per-`(session, tool)` attempt counter |
| `prev_hash` / `hash` | canonical SHA-256 chain, `GenesisHash` at seq 1 — same canonical-JSON hashing discipline as exgress (`exgress.receipt.v1` domain string, duplicate-key-rejecting parse) for tamper-evidence |
| `occurred_at` | local wall clock — **documented gateway contract**: the CLI is the gateway for individuals; client-authored time is a feature of the individual plane (backend §15 owed item says exactly this) |
| `request` / `arguments` | the extracted representation + composite digest (delta 5) — no raw bodies (NFR-A4) |
| `verdict` / `rule` / `reason` / `corrective_action` / `policy_version` / `policy_digest` | the verdict fields the backend §4.6 ingest extension must persist (today they are silently dropped — the reason receipts are a first-class increment) |
| `outcome` | `pass` / `not-applicable` — from the additive allow-response field (decision D1); the coverage substrate: without it `pass` and `not-applicable` allows are indistinguishable (ledger R1) |
| `code` | `policy_violation` · `shadow` · `not_configured` · `evaluator_unavailable` · `quota_exceeded` · `extraction_failed` |
| `shadow` | flag; shadow records never leave the machine until an org exists to ingest them into, and then only via consented sync (delta 8) |
| `decision_latency_ms` / `receipt_id` / `upstream_status` | as exgress |

Writer properties: single-writer O_APPEND line-buffered writes; a kill mid-write can only truncate the tail — the reader tolerates and reports a torn trailing line (test: kill mid-write → file stays parseable, launch plan §11.3). **An append failure (disk full, I/O error) never blocks or denies the call** — the verdict is already in hand and blocking every tool call on a full disk contradicts NFR-A6; the drop is counted and surfaced in `status`, and rotation frees space first (ledger R13; test G5). Rotation per delta 7. Canonical hashing: `canonical.go` is copied from exgress `internal/receipts` (decision D3) with byte-identical behavior pinned by the shared golden vectors — `exgress/internal/receipts/testdata/hash_vectors.json`, generated 2026-12-17 (T4); agent-kit's contract suite runs the identical file from Phase 1. `sync` advances a persisted watermark (a config-side cursor, not policy state).

## §8 Claude Code plugin (FR-A8)

Marketplace = this repo (`.claude-plugin/marketplace.json` at root, plugin directory beneath — launch plan §6). Distribution v0 is this git-based marketplace; the reviewed Anthropic marketplace is a follow-up, not a launch dependency.

- **`hooks/hooks.json`:** `PreToolUse` on `Bash`, `Write`, `Edit`, `WebFetch`, and `^mcp__` (regex matcher), each invoking the check with a ~10 s timeout. **Fail-closed wrapper delta:** commands are pinned as `principia check || exit 2` so the §9 contract holds even when the binary is missing, SIGKILLed, or signal-exited — the kill-the-binary E2E (§11 here) must not depend on runtime semantics — **verified 2026-12-17: no block-on-failure field exists in the hooks runtime** (exit-code semantics only; the launch plan's `onFailure: "block"` is aspirational), so the wrapper is the sole mechanism (ledger R5).
- **Slash commands:** `/principia:status`, `/principia:packs`, `/principia:sync` — thin wrappers over the CLI.
- **Not-configured is not fail-closed silence:** shadow mode allows with guidance in the reason (§6.3 step 3); no key or no pinned pack renders as next-step guidance, never as unreadable deny-noise.
- **Demo mode = shadow mode** (launch plan §6): the receipts-by-hand wedge — value demonstrated before the account exists. Labeled, never blocks, arguments stay local (§9 of the launch plan; consented first upload per §8 step 6).
- **Clean uninstall:** deleting the plugin directory removes every hook; the binary and buffer remain but enforce and upload nothing. No ambient permissions requested.

## §9 The fail-closed translation layer (launch plan §5.1 — the enforcement surface)

Exit codes are the enforcement surface; Claude Code blocks **only on exit 2**. The wrapper therefore:

| Inside `principia check` | Wrapper emits | Effect in Claude Code |
|---|---|---|
| allow verdict (`pass` only) | exit 0 + allow JSON (`permissionDecision: "allow"`) | call proceeds |
| deny verdict (fail, fault-bearing indeterminate, fault-bearing not-applicable) and extraction failure | exit 0 + deny JSON (`permissionDecision: "deny"`, reason + corrective action) | call blocked, reason rendered |
| shadow / not-configured | exit 0 + allow JSON + guidance reason | call proceeds, calmly labeled |
| keyed, no pack pinned (`rule: "no_policy_pinned"`, decision D2) | exit 0 + allow JSON + guidance reason, receipt `not_configured` | call proceeds, guidance rendered; enforcement starts post-pin |
| evaluator unreachable, timeout, non-200, garbage body, quota block, malformed hook input, bug, panic | **exit 2** + stderr explanation (`code: …`) | call **blocked** — fail-closed |

The verdict-source column mirrors the evaluator router as built (launch plan §15: `pass` is the only unconditional allow; fault-bearing not-applicables deny; unknown outcomes deny). Every exit-2 path still writes a receipt (§7) — internal failures are receipts with codes, not exceptions. `onFailure` semantics are additionally guaranteed by the `|| exit 2` wrapper (§8). This table is the golden test matrix (§11) — it is gated by the kill-the-binary E2E, a launch gate. **One code-level mapping function implements this table (ledger R11); §6.3's steps and §11's golden cases derive from it — never edit one location alone.**

## §10 Security and trust posture

- **Open source, SLSA-attested builds, Homebrew tap** — the AI-Hulud counter is verifiability; provenance is a launch gate (launch plan §9).
- **The plugin requests nothing ambient:** hooks run one binary; no shell interpolation of tool-call content anywhere in hooks.json; clean uninstall.
- **No secrets beyond the two keys** (NFR-A2); keychain storage with 0600 file fallback; neither key is ever logged or rendered in full (`status` shows fingerprints).
- **Pairing abuse bounds are the backend's** (§4.4: ≥128-bit codes, single-claim, per-account/per-IP claim limits, hijack detection); the CLI's job is to *surface* the hijacked state loudly, not to re-implement the bounds.
- **Shadow mode is honest:** labeled, never blocks, arguments never leave the machine; first upload consented.

## §11 Test plan (launch plan §11 items 3–4 + the wrapper matrix)

1. **Golden-contract tests** against the hook-spec cases (data-plane §10 verbatim set, caller-side): happy allow, happy deny with corrective action, non-200, garbage body, timeout, unknown verdict — each pinned to its §9 row.
2. **Wrapper-contract tests:** the §9 table as executable cases — including malformed stdin → exit 2, extraction failure → exit 0 deny JSON, quota → exit 2.
3. **Receipt-buffer crash tests:** kill mid-write → file stays parseable (torn tail tolerated and reported); rotation under cap; watermark never advances on failed sync.
4. **Pairing tests:** expiry, single-claim, hijack surfacing, secret-shown-once.
5. **Kill-the-binary E2E (launch gate):** mid-session, SIGKILL `principia` and poison PATH → next tool call **blocked** (exit 2 via the `|| exit 2` wrapper), session recovers cleanly when the binary returns.
6. **E2E (with backend + plugin):** scripted Claude Code session driving a deny with corrective action; receipt visible in the portal ledger (needs backend §4.3/§4.4/§4.6 increments live).
7. **Latency harness** (`bench/`): end-to-end hook latency (spawn + TLS + RTT) distribution report — feeds the §13 beta measurement; no gate in M1 beyond the server's own NFR-D1 gate.

## §12 Milestones

- **M1 (this repo's launch scope):** `check` + extraction + §9 translation + shadow mode; receipts buffer + canonical chain; `status` with coverage; `login` + `packs` against the backend increments; manual `sync` with consent; plugin (hooks + commands + marketplace.json); GoReleaser + SLSA + tap.
- **M2:** `mcp serve` (proxy mode, shown-and-doomed `tools/list`, per-server extraction); automatic sync; `run --` / `daemon` if beta demand says so; registry listings after the plugin is public.
- **M3 (dependent, not in this repo's critical path):** the local Go engine — the CLI becomes the first consumer; dual-engine drift bounded by the synthesized corpus (launch plan §10).

**M1 prerequisites (ledger R9):** repo bootstrap — git init, OSS license choice, GitHub repo, Homebrew tap repo — none of which exist yet; open source + SLSA + `brew install principia` are launch gates (launch plan §9). **Visibility (user decision, 2026-12-17): both repos are PRIVATE during development** — nothing tested yet and the design doc is pre-launch IP; the public flip is a launch-time step alongside the first SLSA-attested release. At flip: decide keep-vs-strip for the appended review record (private-repo links and the internal run id were already scrubbed 2026-12-17).

**Build-order note (backend dependencies):** `check` + shadow + status-coverage + the receipts buffer are buildable **today** (the eval service is deployed; shadow needs no backend). `login` waits on §4.4 pairing endpoints; `packs` on §4.3; `sync` on §4.5 caps + §4.6 ingest extension.

## §13 Risks

- **Hook latency tax** (process + TLS + RTT per call): measured in beta via §11.7; exits are the daemon (M2) and the M3 local engine. Default budgets (delta 6) bias to failing fast over hanging toward the 10 s ceiling.
- **Residual fail-open hole (ledger R6):** the ~10 s runtime hook timeout converts a *pathological* hang (SIGSTOP-ed process, blocked keychain prompt) into an **allow** — the one path where a call proceeds without a verdict (web-verified: hook failures/timeouts may default to proceeding). Mitigation: internal budgets (delta 6) stay strictly under the runtime timeout so ordinary failures exit 2 well before the kill; the residual is process-level pathology only.
- **Claude Code hook-schema drift** (delta 4): JSON envelope pinned at build; exit codes are the drift-proof floor.
- **Data-plane availability is a global deny storm at individual scale** (launch plan §13): the CLI cannot fix it, only render it calmly (`evaluator_unavailable` + receipt) — mitigations are server-side (lazy boot, HA pair, M3 engine).
- **Sync doubles as the privacy boundary:** nothing uploads except `sync`, nothing uploads before consent, shadow stays local. Any future automatic-sync work must re-visit the consent model explicitly.

## §14 As-built deltas

*Entries land here as builds confirm or amend §4.1's pre-registered deltas, mirroring the launch plan §15 convention. Phase 1 build (2026-12-17): internal/{config,hookspec,extract,receipts,evaluate,shadow,cli} + `check`/`status`. Confirmed without deviation: the §9 translation exists ONCE (`internal/evaluate.Translate`, ledger R11); hook-stdin parsing lives only in the check adapter (R12); canonical hashing is the verbatim exgress copy passing the identical shared vectors with NO `-update` flag on this side (D3); the guidance-allow branch (D2) and the additive `outcome` (D1) are as decided.*

1. **Receipt wire keeps exgress field names.** §7's table wrote `occurred_at` / `decision_latency_ms` / `request`; the built Record keeps the exgress schema's `time`, `latency_ms`, and flat request fields (`request_digest`/`method`/`host`/`path`/`tool`) — the shared Record schema is the artifact, and the backend's `from_receipt_line` ingest reads `time`/`receipt_id`/`identity`/`tool`/`arguments` today. The v0.2 renames apply where hook-spec defines them (`identity.organization`, `policy_digest` — exgress's `snapshot_id` is superseded by `policy_digest`, carried under the new name, not duplicated); `outcome` is additive. §7's field table documents CONTENT, not wire names.
2. **Two receipt codes beyond §7's six:** `malformed_input` and `internal` — the §9 table requires receipts on every exit-2 path (AGENTS.md: "a receipt carrying its failure code"), and the six listed codes did not name the check-adapter contract rows. Exgress precedent (`CodeInternal`) covers the second.
3. **Unknown tools (no table row) are `extraction_failed` denies**, not silent pass-throughs: only the delta-5 rows exist; a hook matcher and the table must move together, and a mismatch is a loud structured deny with a next step — never shipping an unclassified tool's input verbatim.
4. **Composite digest pinned:** `sha256(method \0 host \0 path \0 query \0 canonicalJSON(arguments))` — exgress's five-part shape with the extracted arguments as the body-analogue, canonicalized by the D3 canonical-JSON discipline but WITHOUT the `exgress.receipt.v1` domain prefix (that domain marks receipt-hash preimages; injecting it into a request digest would be the cross-type confusion domains exist to prevent — shape-compatible with exgress's digest, not byte-compatible, which nothing requires). All Bash calls share one digest by design (unclassified calls are the same request shape to the engine).
5. **Rotation mechanics:** rotation triggers lazily before the append that finds the file at the cap and rewrites IN PLACE under the session flock (`ftruncate` + rewrite — no rename, which would orphan the appending fd). The dropped counter (R8/R13 losses) and a separate `synced-pruned` count (uploaded prefix drops — housekeeping, not loss) are tracked distinctly.
6. **seq never resets below the watermark:** a lost buffer with a surviving config re-roots the chain (prev_hash = Genesis at seq = watermark+1) rather than reissuing server-colliding (chain_id, seq) pairs — the concrete mechanics behind R7's "never regenerate".
7. **Deny-with-outcome tolerates-and-strips:** an out-of-contract `outcome` on a deny is normalized away, not rejected — a contract-violating server must not flip a policy deny into an `evaluator_unavailable` block.
8. **Coverage classifier:** decided = `outcome: pass`, pre-D1 outcome-less allows (conservative), and denies (always decided); `not-applicable` by outcome; shadow/`not_configured` surfaced as its own bucket; internal failures and extraction blocks counted as failed/other — never silently folded into either side.
9. **Phase-1 credential seam:** `PRINCIPIA_EVALUATOR_TOKEN` (env) carries the keyed path until `login` ships the keychain store; `PRINCIPIA_CONFIG_PATH` / `PRINCIPIA_DATA_HOME` relocate state for tests and non-standard installs.
10. **Concurrency model:** one writer session at a time — a check invocation holds an exclusive flock on `<buffer>.lock` from Open to Close (parallel Claude Code hook calls serialize); readers (`status`) never lock and tolerate a torn tail. The hot path verifies chain STRUCTURE (linkage + seq contiguity); full re-hash verification is `VerifyFile` (offline), keeping sha256 re-computation out of the per-call path.
11. **URL userinfo redaction (WebFetch):** credential-bearing URLs (`https://token@host/…`) are stripped of userinfo before entering the evaluate request, the receipt, and any later consented sync — and extraction ERROR text is redacted too, since a `url.Parse` failure message quotes the input and Detail flows into the deny JSON and the receipt. Delta 5 says extract the url; the payload boundary (NFR-A4/§13) says never ship a secret that happened to be in the input — the latter wins.
12. **Budgets clamp, not reject:** configurable budgets past the hook runtime timeout are clamped in `Load` (overall ≤ 8 s, connect ≤ overall) — a budget at or past the runtime kill reintroduces the R6 fail-open residual (a slow evaluator becomes an allow), but failing loud would block every call over a config nit.
13. **Unknown `outcome` values tolerate-and-keep on allows** (completing as-built note 7): a third outcome value added server-side — the exact evolution v0.x permits — parses, rides verbatim into the receipt, and coverage counts it decided. Rejecting it would convert every allow into the §13 worst-case deny storm.
14. **Pipeline order is receipt → emit, and a failed emit blocks:** §6.3's order of operations is implemented literally (receipt lands before the decision JSON), and a failed/short stdout write on an exit-0 row falls back to exit 2 + stderr — "no output, exit 0" proceeds in the hooks runtime, so that fallback is the categorical close of the one render-as-allow path.
15. **Hook-input numbers are json.Number end to end:** the check adapter decodes tool_input with `UseNumber()`, so MCP pass-through arguments keep their literal tokens through the evaluate request, the receipt, and the chain hash — the canonical writer's `json.Number` discipline (D3) has no float64 case by design, and a float64 decode would have hard-blocked every keyed `mcp__` call carrying a number.
16. **Rotation-rewrite failure resets the chain honestly:** rotation fires under disk pressure, so the in-place rewrite itself can fail — the kept suffix is then counted lost (the dropped counter), chain state resets to (watermark, Genesis), and the buffer stays openable; appends never link to hashes no longer on disk. A tail below the watermark (external truncation/rollback) fails closed AT OPEN with a precise corruption error instead of emitting a gap that bricks every later Open.

---

## REVIEW RECORD (plan-eng-review 2026-12-17)

Fixed target: `docs/cli-design.md` — this file, the CLI requirements & design doc. Reviewer: ZCode `/plan-eng-review` (gstack). Evidence sources: principia-backend `app/eval/{schemas,evaluate}.py`, `app/services/traffic_samples.py`, live eval service probes (deploy run succeeded; `/health` 200; anonymous `/v1/evaluate` 401), web verification of the Claude Code hooks runtime, launch plan `onboarding-individual-launch-plan.md`.

### Scope record (complexity gate B, 2026-12-17)
feature answers: no cuts proposed — M1 scope is the committed launch-plan scope (§12 here); M2/M3 deferrals stand
structure: A — Original §2 layout (answer ref: structure selector, this session)
accepted scope: full M1 per §12 under the §2 layout; no scope reduction
pending remedies: none — R1 approved (D1=A, additive outcome field), R2 approved (D2=A, guidance allow); R3–R10 recorded corrections (no questions; evidence cited inline; doc-body amendments applied 2026-12-17)
Scope Challenge result: scope accepted as-is (both remedies are contract/rendering fixes within the committed M1 scope; no reduction; structure preserved)

## Decision ledger

### R1: FR-A5 coverage metric is unimplementable from the v0.2 response as built
Finding: F1, CRITICAL, confidence 10/10, docs/cli-design.md:48,213 + principia-backend/app/eval/evaluate.py:128-130 — reviewer: plan-eng-review
Plan baseline: original proposal — coverage ("% of recent calls not-applicable vs decided") derived from the receipt buffer tail (delta 3, line 213).
Runtime evidence: evaluate.py:128-130 returns `EvaluateResponse(verdict="allow", policy_version=…, policy_digest=…)` for **both** `pass` and fault-free `not-applicable`; schemas.py:80 pins `verdict: Literal["allow","deny"]`. No field distinguishes them — the buffer cannot answer "not-applicable vs decided". VERIFIED by reading both files.
Comparison grid:

| Choice | Current | A: additive `outcome` field | B: server-side stats endpoint | C: drop coverage |
|---|---|---|---|---|
| FR-A5 coverage in `status` | specified, unimplementable | computable from local receipts | needs a NEW per-token stats endpoint (mgmt token is operator-only today) | absent |
| eval response contract | v0.2 as built | + `outcome` on allow responses (additive; v0.x pre-GA permits; spec doc updated) | unchanged | unchanged |
| backend work owed | — | small: schemas.py + evaluate.py + §4.6 ingest carries outcome into receipts | larger: new endpoint + auth surface | none |
| launch plan §12 not-applicable rate (mandated silent-no-enforcement detector) | unimplementable | implementable via synced receipts | implementable server-side | lost |

Question D1: The CLI's `status` coverage and the launch plan's §12 not-applicable rate cannot be computed — `pass` and `not-applicable` return byte-identical allow responses (evaluate.py:128-130). How should the contract change?
ELI10: the server says "OK" the same way whether a policy actually decided the call or no rule even looked at it — so the CLI can't tell "enforcing" from "pretending". Recommendation: A because hook-spec v0.x is explicitly additive-before-GA, the change is one optional field, and it feeds both the status coverage and the portal metric from data already flowing.
Header: Coverage fix
Options:
A) Additive `outcome` field (Recommended) — eval service stamps `outcome: "pass" | "not-applicable"` on allow responses (deny is always decided); CLI persists it in receipts; §4.6 ingest extension carries it to the portal. Backend: ~small change in `app/eval/`, spec doc + contract tests updated. Risk: none for existing clients (extra response fields are ignored).
B) Server-side stats endpoint — eval service exposes per-org/per-token outcome aggregates; CLI polls it for `status`. Cost: new endpoint, new auth surface (the mgmt token is operator-only today), another network hop in `status`; coverage then depends on server retention, not the local ledger.
C) Drop coverage from v1 status — remove FR-A5 coverage and the §12 metric. Narrows the committed launch scope (§4.3/§5/§12 all mandate the detector); coverage cost: the silent-no-enforcement failure mode goes undetected until a user complains.
State: approved
Actual answer: D1 = A) Additive `outcome` field (this session)
Accepted scope: eval service adds `outcome: "pass" | "not-applicable"` on allow responses (additive, pre-GA legal); CLI reads `outcome` into receipts (§7 field list + delta 3 amended); the §4.6 ingest extension carries it to the portal; spec doc + contract cases updated; FR-A5/§6.5 coverage becomes computable. Backend work item joins §5.3's owed list.
History: baseline (coverage from buffer tail) was unimplementable as built — evaluate.py:128-130 verified; resolved by the additive field.

### R2: keyed-but-no-pinned-pack renders as per-call deny-noise
Finding: F2, CRITICAL, confidence 9/10, docs/cli-design.md:203,252 vs launch plan §6 (line 148) — reviewer: plan-eng-review
Plan baseline: the doc handles only the no-key branch (shadow + guidance, line 203); the server's `no_policy_pinned` structured deny (evaluate.py:87, as-built decision) flows through as an ordinary exit-0 deny on **every** tool call until a pack is pinned.
Runtime evidence: launch plan §6 mandates "if status shows no key **or no pinned pack**, the hook returns a structured 'not-configured' result rendered as guidance … instead of denying every call into unreadable noise". The doc's §6.3/§9 miss the second branch. VERIFIED against both texts.
Comparison grid:

| Choice | Current doc | A: guidance allow | B: guidance deny | C: keep server deny |
|---|---|---|---|---|
| keyed, no pin → hook result | deny-noise (`no_policy_pinned` deny per call) | exit 0 allow + guidance reason + receipt `code: "not_configured"` | exit 0 deny JSON + guidance reason | unchanged deny-noise |
| launch plan §6 compliance | violates | compliant | deviates (plan says guidance *instead of* denying every call) | violates |
| enforcement posture | deny | allow — same posture as shadow (value-demo mode; nothing enforced yet either way) | deny (fail-closed but noisy) | deny |
| receipt code | policy_violation | not_configured | not_configured | policy_violation |

Question D2: A freshly-paired user with no pinned pack gets every tool call denied with `rule: no_policy_pinned` until they pin something — exactly the deny-noise the launch plan §6 forbids for not-configured. How should `check` render that state?
ELI10: right after login but before picking a policy, every single agent action would get blocked with a technical error — the plan says that moment should show friendly "pick a starter pack" guidance instead. Recommendation: A because the plan text mandates it, it mirrors the shadow posture (nothing is enforced before a pin exists anyway), and the receipt still records `not_configured` so the state is visible in `status` and the portal.
Header: No-pin render
Options:
A) Guidance allow (Recommended) — special-case `rule == "no_policy_pinned"` in `check`: exit 0 allow JSON whose reason is the one-line guidance, receipt `code: "not_configured"`; `status`/`coverage` surface it; pinned-pack enforcement begins on the next call (cache-miss propagation). Adds the missing §9 row + §6.3 branch.
B) Guidance deny — keep the block but replace the reason with actionable guidance. Fail-closed-honest, but contradicts the plan's explicit "instead of denying every call" and makes minute-one unusable.
C) Keep server deny — doc unchanged; every pre-pin call is a deny. Non-compliant with launch plan §6.
State: approved
Actual answer: D2 = A) Guidance allow (this session)
Accepted scope: `check` special-cases `rule == "no_policy_pinned"` → exit 0 allow JSON with the one-line guidance reason, receipt `code: "not_configured"`; new §9 row + §6.3 branch; `status`/coverage surface the state; enforcement begins on the next call post-pin.
History: baseline doc rendered the server's structured deny verbatim (deny-noise) — launch plan §6 mandates guidance for the no-pinned-pack state.

### R3: pairing-code entropy arithmetic is off by ~2.5× (launch plan §4.4, reflected in §5.3 here)
Finding: F3, INFORMATIONAL, confidence 10/10, launch plan line 89 + docs/cli-design.md §5.3 table — reviewer: plan-eng-review
Correction (numbers row): 10 chars from a 32-char alphabet = 32^10 = 2^50 ≈ 50 bits, not the claimed ≥128 bits. ≥128 bits needs ≥26 chars at 32-alphabet, or 22 chars at base64url (64-alphabet). Backend-owned spec; settle before the §4.4 build; §5.3 here inherits the claim. Disposition: recorded correction + TODO proposal (backend).

### R4: `request.method` never pinned for non-HTTP tools
Finding: F4, INFORMATIONAL, confidence 8/10, docs/cli-design.md:144 + app/eval/schemas.py:52 (`method: str` required) — reviewer: plan-eng-review
Correction: §5.1's request-fill paragraph derives method/host/path but never pins the `method` value for Write/Edit/WebFetch (no HTTP method exists). Pin per-tool constants in the delta-5 table (e.g. `WRITE`/`EDIT`/`FETCH`); the engine ignores method (rows match on `(business_unit, tool)`), but the schema requires a non-empty string and golden tests should pin it. Disposition: recorded correction.

### R5: `onFailure` does not exist in the Claude Code hooks runtime
Finding: F5, INFORMATIONAL, confidence 8/10, docs/cli-design.md:238 — reviewer: plan-eng-review (web-verified)
Correction: no evidence any block-on-failure field exists in the hooks runtime (exit-code semantics only; launch plan's `onFailure: "block"` is aspirational). The `|| exit 2` wrapper is the sole mechanism — state it definitively, drop the "if the runtime supports it, both are set" hedge. Disposition: recorded correction.

### R6: residual fail-open hole — hook timeout kills a hung check and the call proceeds
Finding: F6, INFORMATIONAL, confidence 7/10, docs/cli-design.md delta 6 + §13 — reviewer: plan-eng-review (web-verified: hook failures/timeouts may default to proceeding)
Correction: the ~10 s runtime timeout protects latency but converts a pathological hang (SIGSTOP, blocked keychain prompt) into an **allow** — the one fail-open path. Internal budgets (2 s/5 s) keep normal operation exiting before the runtime kills the hook; name the residual explicitly in §13. Disposition: recorded correction.

### R7: chain_id storage unpinned — regeneration could defeat server-side dedupe
Finding: F7, INFORMATIONAL, confidence 7/10, docs/cli-design.md:222 — reviewer: plan-eng-review
Correction: "generated at first run" without a storage location; if it lives beside the buffer and the buffer is wiped/reinstalled, a fresh chain_id + reset seq collides with the old chain on the server's dedupe key. Pin chain_id in config.toml, never regenerated on rotation or buffer loss. Disposition: recorded correction.

### R8: buffer rotation wording contradicts the fail-safe promise in one edge
Finding: F8, INFORMATIONAL, confidence 7/10, docs/cli-design.md:99 — reviewer: plan-eng-review
Correction: "drop-oldest past the last synced watermark" is ambiguous when unsynced receipts alone exceed 16 MiB — then drop-oldest loses unsynced records, the one case FR-A7's "never loses a receipt" can break. State the exception explicitly (bounded disk wins; loud dropped counter in `status`). Disposition: recorded correction.

### R9: distribution bootstrap missing from M1 scope (repo, license, tap)
Finding: F9, INFORMATIONAL, confidence 8/10, docs/cli-design.md §2/§12 — reviewer: plan-eng-review
Correction: the directory holds only this doc — no git init, no LICENSE, no GitHub repo, no tap repo; open source + SLSA + `brew install principia` are launch gates (launch plan §9). Add M1 prerequisite tasks (git init, OSS license choice, repo creation, tap bootstrap). Disposition: recorded correction + TODO proposal.

### R10: "quota remaining" has no backend surface to read from
Finding: F10, INFORMATIONAL, confidence 8/10, docs/cli-design.md:213 + app/eval (no 429/quota machinery exists) — reviewer: plan-eng-review
Correction: §4.5 M1 ships a rate limit, not usage reporting; no response header/body carries quota state today. Pin `status` to "quota: unknown until the backend exposes it; 429s observed: N" instead of implying a derivable remaining value. Disposition: recorded correction.

### R11 (Section 1): the exit-code translation mapping lives in three hand-synced doc locations
Finding: F11, INFORMATIONAL, confidence 7/10, docs/cli-design.md §6.3 / §9 / §11.1 — reviewer: plan-eng-review
Correction (red-flag 8, hand-synced list): the verdict→exit mapping appears in §6.3's steps, the §9 table, and §11's golden cases; an agent editing one can miss the others. At build time it must exist ONCE in code — a single mapping function (internal/evaluate or internal/check) with the §9 table as its spec and the golden tests generated from it. Disposition: recorded correction (applied to §9).

### R12 (Section 1): contain the Claude Code hook-stdin schema to one adapter boundary
Finding: F12, INFORMATIONAL, confidence 7/10, docs/cli-design.md §2 (internal/extract) — reviewer: plan-eng-review
Correction (red-flag 2, information-leakage guard): hook-stdin parsing (Claude Code's external schema) belongs to the `check` command adapter; `internal/extract` consumes domain types — otherwise the Claude Code wire shape leaks across modules. Disposition: recorded correction (applied to §2).

### R13 (Section 1, the review's one failure-mode critical gap): receipt-append failure semantics unpinned
Finding: F13, INFORMATIONAL, confidence 7/10, docs/cli-design.md §6.3 step 5 + §7 — reviewer: plan-eng-review
Runtime evidence: the doc orders "append receipt (§7) → emit" and specifies torn-tail tolerance, but never states what happens when the append itself fails (disk full, I/O error) — unhandled, untested, silent as written.
Correction: receipt-write failure must NEVER block or deny the call (the verdict is already in hand; blocking every tool call on a full disk contradicts NFR-A6 and the enforcement contract): count the drop, surface it in `status`; rotation frees space first. Disposition: recorded correction (applied to §7) + test G5.

### R14 (Section 2): relative-path extraction rule unpinned
Finding: F14, INFORMATIONAL, confidence 8/10, docs/cli-design.md §4.1 delta 5 — reviewer: plan-eng-review
Correction: Claude Code `tool_input.file_path` may be relative; the hook stdin carries `cwd` — pin extraction to resolve paths against `cwd` before sending `path` (packs bound absolute project roots). Disposition: recorded correction (applied to delta 5) + golden case in G1.

### R15 (Section 2): receipt canonical hashing — shared mechanism with exgress, mechanism undecided
Finding: F15, INFORMATIONAL, confidence 8/10, docs/cli-design.md §7 + exgress/internal/receipts/canonical.go:17 — reviewer: plan-eng-review
Runtime evidence: exgress owns a concrete tested implementation (`canonical.go`, `recordHashDomain = "exgress.receipt.v1\n"`, `receipts_test.go`/`verify.go`); the doc references the discipline but implies a fresh Go implementation. Two first-party callers exist (exgress writer/verifier; agent-kit receipts) — shared-code rubric applies; Go `internal/` blocks direct import, so the choice is copy-vs-module-vs-independent.
Comparison grid:

| Choice | A: copy + shared golden vectors | B: shared Go module | C: independent implementations |
|---|---|---|---|
| drift risk | bounded — identical (record → canonical bytes → hash) vectors run in both suites | none — one implementation | unbounded between release cycles |
| dependency cost | none | new module lifecycle + version pinning + exgress release coupling | none |
| effort | ~small (copy ~100 lines + vectors file) | larger (module scaffolding, CI in both repos) | small now, paid later |
| launch plan §2 "share the Record schema and nothing else" | compatible (vectors are the schema's enforcement) | stretches the decision | compatible |

Question D3: agent-kit must reproduce exgress's canonical receipt hashing byte-identically (offline verification and the portal's chain checks depend on it). How should the two Go implementations be kept from drifting?
ELI10: two codebases will compute the same tamper-proof seal on receipts; if they ever disagree on formatting, one side's receipts stop verifying. Recommendation: A because it honors the launch plan's share-nothing repo decision, costs ~100 copied lines, and test vectors pin byte-identical behavior forever — a whole shared module for one function is coupling without payoff.
Header: Hash sharing
Options:
A) Copy + shared golden vectors (Recommended) — copy `canonical.go` into internal/receipts; commit a shared vector file (record → canonical bytes → hash triples) generated from exgress's tests into both repos' contract suites; any future schema change regenerates vectors in exgress first.
B) Shared Go module — extract a `principia-record-go` module both repos import. One implementation, but a new release lifecycle, version pinning, and cross-repo CI coupling for ~100 lines — stretches the plan's explicit share-nothing decision.
C) Independent implementations — each repo implements from prose. Cheapest today; drift is caught only when a receipt fails verification in production.
State: approved
Actual answer: D3 = A) Copy + shared golden vectors (this session)
Accepted scope: internal/receipts carries a copy of exgress `canonical.go` (decision D3); a shared golden-vector file (record → canonical bytes → hash triples) generated from exgress's tests lives in BOTH repos' contract suites; exgress regenerates vectors first on any schema change.
History: baseline implied a fresh implementation from prose — two first-party callers verified (canonical.go + the proposed agent-kit receipts).

---

## REVIEW BODY (2026-12-17)

### Working plan
The plan is this document (§1–§14), amended in place per the ledger: additive `outcome` field on allow responses (D1), `no_policy_pinned` guidance-allow branch (D2), canonical-hash copy + shared vectors (D3), and the R3–R14 factual corrections. Repo layout confirmed as §2 (structure selector A). The amended doc is the build-ready spec.

### NOT in scope
- M2 items — `mcp serve`, `run --`, `daemon`, automatic sync, registry listings — deferred and demand-gated by the launch plan (§10 M2).
- M3 local engine + corpus synthesis — separate increment with its own precondition (launch plan §10 M3).
- Portal receipt ledger view + webapp workspace switcher — `principia-webapp` work (launch plan §2), different repo.
- Object-store durability gate (§14 of the launch plan) — backend M1 entry gate, not CLI scope.

### What already exists
- **Evaluator service** — deployed and live-verified this review (run 49962201479 success; `/health` 200; anonymous `/v1/evaluate` 401). Reuse, not rebuild.
- **Receipt Record schema + canonical hashing** — exgress `internal/receipts/canonical.go` (tested, `recordHashDomain` at canonical.go:17) — copied with shared vectors per D3; `from_receipt_line` ingest exists and awaits the §4.6 extension.
- **Release machinery** — exgress `.goreleaser.yaml` + `release.yml` with SLSA/provenance: the template for agent-kit's identical setup.
- **Claude Code hooks runtime semantics** — web-verified 2026-12-17: `hookSpecificOutput.permissionDecision` envelope, exit-2 blocks, timeout field exists, no `onFailure` field.
Safer separation: agent-kit stays its own repo per launch plan §2 (blast-radius asymmetry; shares the Record schema and nothing else) — nothing was merged into exgress, and D3's copy+vectors keeps even the hash coupling test-bounded rather than import-coupled.

### Failure modes (per new path)
| Path | Realistic failure | Coverage | User sees |
|---|---|---|---|
| check → evaluate | evaluator down / timeout / 5xx | §11.1/§11.2 golden; exit 2 + receipt | calm blocked reason, fail-closed |
| check → receipt append | disk full / I/O error | test G5; never blocks the call (R13) | verdict proceeds; drop counted in `status` |
| sync → traffic-samples | backend down / 429 | watermark untouched; calm block | "N buffered, will retry"; data retained |
| login → pairing | expiry / hijack / claim-by-other | §11.4 | distinct calm terminal states |
| hook runtime | binary missing / SIGKILLed | `|| exit 2` wrapper; kill-the-binary E2E (launch gate) | call blocked |
| hook runtime | pathological hang past ~10 s timeout | R6 residual — named fail-open hole | call proceeds (documented; budgets minimize) |

Critical gaps flagged: **1** (receipt-append failure, R13) — resolved by the applied correction + test G5.

### Worktree parallelization strategy
Two lanes; mostly sequential (one primary module).

| Step | Modules touched | Depends on |
|------|----------------|------------|
| repo bootstrap | git init, LICENSE, `.goreleaser.yaml`, tap repo | — |
| core check + receipts | internal/{hookspec,extract,evaluate,receipts,shadow} | bootstrap |
| status + sync | internal/cli, consent flow | core |
| login + packs | internal/{pairing,packs} | backend §4.3/§4.4 increments (blocked) |
| plugin + release | plugin/, GoReleaser, SLSA, tap | core |

Lane A: bootstrap → core → status/sync → plugin+release (start now). Lane B: login/packs (starts when backend §4.3/§4.4 land). Conflicts: none — disjoint packages; `internal/cli` wires both lanes sequentially.

## Implementation Tasks
Synthesized from this review's findings. Each task derives from a specific finding above. Run with Claude Code or Codex; checkbox as you ship.

- [ ] **T1 (P1, human: ~2h / CC: ~15min)** — principia-backend — stamp additive `outcome` on allow responses
  - Surfaced by: R1/D1 — evaluate.py:128-130 makes pass and not-applicable indistinguishable
  - Files: `app/eval/schemas.py`, `app/eval/evaluate.py`, eval contract cases/tests
  - Verify: contract case asserts `outcome: "pass"` on pass-allows and `"not-applicable"` on no-row-bind allows; latency bench unchanged
- [ ] **T2 (P1, human: ~1h / CC: ~15min)** — principia-agent-kit — repo bootstrap
  - Surfaced by: R9 — open source + SLSA + tap are launch gates with no repo existing
  - Files: git init, LICENSE (OSS choice), GitHub repo, `.goreleaser.yaml` scaffold, `principiaos/tap` repo
  - Verify: repo public; release workflow dispatchable; `brew install principia` path exists end-to-end on a tag
- [ ] **T3 (P2, human: ~30min / CC: ~5min)** — principia-backend docs — fix §4.4 pairing entropy spec
  - Surfaced by: R3 — 10 chars × 32-alphabet = 2^50 ≈ 50 bits, not ≥128
  - Files: `onboarding-individual-launch-plan.md` §4.4
  - Verify: spec names a ≥128-bit encoding (≥26 chars @32-alphabet or 22 chars base64url) before the §4.4 build starts
- [x] **T4 (P2, human: ~1h / CC: ~10min)** — exgress — export golden hash vectors
  - Surfaced by: R15/D3 — byte-identical canonical hashing across repos
  - Files: `internal/receipts` tests → committed vectors file (record → canonical bytes → hash triples)
  - Verify: the copied `canonical.go` in agent-kit passes the identical vectors
- [ ] **T5 (P2, human: ~2h / CC: ~15min)** — principia-backend — §4.6 ingest extension carries `outcome` alongside the verdict fields
  - Surfaced by: R1/D1 + launch plan §4.6 (from_receipt_line today drops verdict fields, traffic_samples.py:339-349)
  - Files: `app/services/traffic_samples.py`, persisted receipt columns, postman folder `10`-adjacent cases
  - Verify: integration case shows verdict + outcome fields persisted and returned in the portal payload

### Unresolved decisions
None — D1=A, D2=A, D3=A approved; R3–R14 are recorded factual corrections with cited evidence.

### Suppressed findings
*(none — no findings fell below the 5/10 confidence display bar)*

### Completion summary
- Step 0: Scope Challenge — scope accepted as-is
- Reality rows: 7/7 tier-1 + 4/4 applicable tier-2 emitted (`PLAN_REALITY` at save); unverified premises: 1 (`^mcp__` regex matcher support — pinned at plugin build)
- Architecture Review: 3 issues found (R11 hand-synced mapping, R12 boundary containment, R13 receipt-append failure — the one critical gap, resolved)
- Code Quality Review: 2 issues found (R14 relative-path extraction, R15 hash sharing → D3)
- Test Review: diagram produced, 19 gaps identified (all carried as required proof in the Test Plan Artifact)
- Performance Review: 0 issues found
- NOT in scope: written
- What already exists: written
- TODOS.md updates: 0 items proposed (all findings became corrections or tasks)
- Failure modes: 1 critical gap flagged (R13, resolved by correction + test G5)
- Unresolved decisions: 0 in this review
- Outside voice: skipped — standing user policy (no external model CLIs for reviews; ZCode sub-agents only); `codex_reviews` config left untouched
- Parallelization: 2 lanes, 1 parallel / 1 blocked-on-backend
- Lake Score: N/A (3 decisions, all kind-based — no completeness scoring applies)

## GSTACK REVIEW REPORT

| Review | Trigger | Why | Runs | Status | Findings |
|--------|---------|-----|------|--------|----------|
| CEO Review | /plan-ceo-review | Scope & strategy | 0 | — | — |
| Outside Review | claude-code (codex-plan-review) | Independent 2nd opinion | 0 | skipped | standing user policy: no external model CLIs (2026-12-12) |
| Eng Review | /plan-eng-review | Architecture & tests (required) | 1 | ISSUES OPEN | 24 issues (5 arch/code-quality + 19 test gaps, all mapped), 0 unresolved, 1 critical gap (resolved) |
| Design Review | /plan-design-review | UI/UX gaps | 0 | — | — |
| DX Review | /plan-devex-review | Developer experience gaps | 0 | — | — |

**OUTSIDE COVERAGE:** claude-code plan-review skipped — standing user policy recorded 2026-12-12 ("no external model CLIs for reviews; use ZCode's own sub-agents"); `codex_reviews` config left enabled-but-unused. Skipped coverage is never counted as clean.
**VERDICT:** ENG CLEARED WITH MAPPED WORK — design approved; every finding resolved as an applied correction or an approved decision (D1/D2/D3); 5 build tasks enumerated; eng review required: satisfied for this document (issues_open = mapped work per convention).

NO UNRESOLVED DECISIONS
