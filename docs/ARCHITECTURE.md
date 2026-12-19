# Architecture

`principia` is a single static binary that sits **outside** an AI coding agent and governs it: for every tool call the agent is about to make, it extracts the call's arguments, obtains a verdict from the Principia evaluator, records a tamper-evident receipt in a local hash-chained ledger, and answers the agent's hook with a permission decision. Verdicts are deterministic — the CLI classifies and transports; it never interprets policy. One process per tool call; no daemon, no ambient permissions.

The enforcement surface is the **process exit code**: the host agent blocks a tool call only when the hook exits 2. Everything else in this document serves that contract.

## Invariants

1. **Fail-closed.** `pass` is the only unconditional allow. Unreachable evaluator, timeout, non-200 status, unusable response body, quota block, malformed hook input, and internal faults all exit 2 — and every one of those paths writes a receipt carrying its failure code. The sole exception is a config file too broken to load: no chain id exists yet, so no receipt can be written, and the config error itself is the surfaced failure. There is no fail-open mode.
2. **One translation.** A single function maps every pipeline state to its exit code, output, and receipt code. The pipeline, the golden test cases, and the table below derive from it.
3. **Receipts are evidence.** Append-only, canonical-SHA-256 hash-chained, written before the decision is emitted on every evaluated path. An append failure never changes a verdict; the loss is counted and surfaced.
4. **Payload discipline.** Only extracted arguments and digests ever leave the machine — file paths and URLs (userinfo stripped), never file bodies or shell command content. Shadow mode emits nothing at all; uploads happen only through an explicitly consented flush.
5. **Calm failures.** Every blocked call renders a one-line, readable explanation naming its cause — the code, or the rule and reason. No stack traces, no deny-noise.

## Components

```mermaid
graph TB
    subgraph host["Host agent (Claude Code)"]
        HOOK["PreToolUse hook<br/>matcher: Bash, Write, Edit, WebFetch, mcp__*"]
    end

    subgraph bin["principia (single binary)"]
        MAIN["cmd/principia<br/>command routing"]
        CHECK["cli/check<br/>pipeline adapter"]
        STATUS["cli/status<br/>report + coverage"]
        SYNC["cli/sync core<br/>consent gate + batched flush"]
        HS["hookspec<br/>wire types + golden cases"]
        EX["extract<br/>per-tool argument table"]
        EV["evaluate<br/>client + verdict translation"]
        SH["shadow<br/>not-configured posture"]
        RC["receipts<br/>hash-chained JSONL buffer"]
        CF["config<br/>local state file"]
    end

    EVALUATOR["Evaluator service<br/>POST /v1/evaluate"]

    HOOK -->|"hook JSON on stdin"| MAIN
    MAIN --> CHECK
    MAIN --> STATUS
    CHECK --> HS
    CHECK --> EX
    CHECK --> EV
    CHECK --> SH
    CHECK --> RC
    CHECK --> CF
    EV -->|"HTTPS, evt_ bearer<br/>2 s connect / 5 s overall"| EVALUATOR
    STATUS --> RC
    STATUS --> CF
    SYNC --> RC
    SYNC --> CF
    RC --> CF
```

| Package | Responsibility |
|---|---|
| `cmd/principia` | Entrypoint. Routes `check`, `status`, `version`; usage errors exit 2 (the fail-closed default). |
| `internal/cli` | Command adapters. `check` is the only place the host agent's wire shape is parsed; `status` renders the ledger; the sync core gates and flushes uploads. |
| `internal/hookspec` | The two wire contracts as types — the host agent's hook protocol and the evaluate request/response — plus the golden contract cases shared by the parse tests and the mapping tests. |
| `internal/extract` | The per-tool argument-extraction table and the composite request digest. Domain types only; no wire knowledge. |
| `internal/evaluate` | The evaluate client (connection budgets, typed failures) and the single verdict→exit translation function. |
| `internal/receipts` | Canonical hashing, the hash-chained JSONL buffer, rotation, the sync watermark, the flush core, and scan/verify. |
| `internal/shadow` | The not-configured posture: guidance text for shadow and unpinned states. |
| `internal/config` | The local state file: chain id, sync watermark, consent, budgets, paths. |

## The check pipeline

```mermaid
flowchart TD
    A["hook JSON on stdin"] --> B{"parses as hook input?"}
    B -->|"no"| R1["receipt: malformed_input"]
    B -->|"yes"| C["extract arguments per tool table"]
    C --> D{"extraction ok?"}
    D -->|"no"| R2["receipt: extraction_failed"]
    D -->|"yes"| E{"evaluator token configured?"}
    E -->|"no"| R3["receipt: shadow<br/>zero network"]
    E -->|"yes"| F["POST /v1/evaluate"]
    F --> G{"call result"}
    G -->|"429 quota"| R4["receipt: quota_exceeded"]
    G -->|"unreachable / timeout / non-200 / garbage"| R5["receipt: evaluator_unavailable"]
    G -->|"deny: nothing pinned"| R6["receipt: not_configured"]
    G -->|"deny"| R7["receipt: policy_violation"]
    G -->|"allow"| R8["receipt: ok (+ outcome)"]
    R1 --> W["append to hash-chained ledger<br/>(failure never changes the verdict)"]
    R2 --> W
    R3 --> W
    R4 --> W
    R5 --> W
    R6 --> W
    R7 --> W
    R8 --> W
    W --> X{"emit"}
    X -->|"exit 0"| Y["decision JSON on stdout:<br/>allow (quiet or guidance reason)<br/>or deny (reason + corrective action)"]
    X -->|"exit 2"| Z["stderr: one-line explanation<br/>with the failure code — blocked"]
```

### The exit-code contract

| Pipeline state | Emitted | Effect in the host agent |
|---|---|---|
| allow | exit 0, allow JSON | call proceeds |
| deny, or extraction failure | exit 0, deny JSON with reason (+ corrective action where the evaluator supplied one) | call blocked, explanation rendered |
| shadow mode, or keyed with nothing pinned | exit 0, allow JSON with guidance reason | call proceeds, calmly labeled |
| unreachable, timeout, non-200, unusable body, quota, malformed input, internal fault | exit 2, stderr naming the code | call blocked — fail-closed |

A config file too broken to load is the first receipt-less exit-2 path: without the chain id no receipt can exist, and the config error is rendered as the block explanation. The second is `check`'s usage-error class (unknown flag, missing flag value, stray positional, check-level `--help`): exit 2 with usage, no receipt — these never occur from a wired host adapter, and any exit 2 blocks fail-closed regardless.

Extraction is fail-closed **before** the evaluator is contacted: a call whose arguments cannot be classified is denied locally with `extraction_failed`. A keyed call whose org has no pinned policy is a guidance **allow** with receipt code `not_configured` — nothing is enforced before a pin exists, and the honest alternative is per-call deny-noise.

## Wire contracts

**Inbound — the host agent's hook protocol.** One JSON object on stdin: `session_id`, `tool_name`, `tool_input`, `tool_use_id`, `cwd`, `hook_event_name` — read under a 1 MiB cap that fails closed on overflow. Numbers are preserved as literal tokens (`json.Number`), never floats, so argument values stay byte-exact through evaluation, receipts, and chain hashes. Trailing data after the object is a contract violation (exit 2). The exit-0 decision envelope is `{ "hookSpecificOutput": { "hookEventName", "permissionDecision", "permissionDecisionReason" } }`. Hooks are registered as `principia check || exit 2` with a runtime timeout comfortably above the CLI's internal budgets, so a missing or killed binary is a block regardless of runtime semantics.

**Outbound — the evaluate request.** HTTPS POST with a bearer evaluator token:

```json
{
  "identity": { "vendor": "principia-cli", "organization": "…", "agent": "claude-code",
                "session": "<host session id>", "claims": { "business_unit_id": "personal" } },
  "request":  { "method": "WRITE|EDIT|FETCH|EXEC|MCP|TOOL", "host": "file | <url host>",
                "path": "<absolute path | url path>", "query": "",
                "digest": "<composite>", "tool": "<host tool name>" },
  "arguments": { "…extracted per tool…" }
}
```

Per-tool extraction: **Write/Edit** extract exactly `{"path": <absolute>}`, resolved against the hook's `cwd` (a relative path with no `cwd` fails extraction rather than guessing a root); **WebFetch** extracts `{"url", "host"}` with any URL userinfo stripped before it leaves the machine — including from error text; **Bash** is unclassified (`{}`): receipted, evaluated, and visible in coverage rather than pretended; **`mcp__*`** passes `tool_input` through verbatim under its full tool name. Any other tool fails extraction — except on the **OpenClaw host** (`check --agent openclaw`), whose matcher-free hook gates every tool: there `exec` mirrors the Bash row, `web_fetch` shares the WebFetch row, and any other tool extracts as unclassified (`TOOL`, `{}`) so it is receipted and evaluated instead of denied for lack of a row (docs/openclaw-support.md). The composite `digest` is SHA-256 over the NUL-byte-separated concatenation of `method`, `host`, `path`, `query`, and `canonicalJSON(arguments)` — the arguments are the body-analogue; no raw bodies exist anywhere in the pipeline.

**Inbound — the evaluate response.** Read under a 1 MiB cap. `verdict` (`allow`/`deny`; anything else is a fail-closed `evaluator_unavailable`), with `rule`, `reason`, and `corrective_action` on denies, `policy_version` and `policy_digest` stamped on every verdict, and the additive `outcome` field (`pass` / `not-applicable`) on allows — the coverage substrate that distinguishes "a policy decided this" from "no rule looked at it". Unknown fields are tolerated; an unknown outcome value on an allow is kept verbatim rather than rejected, so additive server evolution cannot become a deny storm. Every failure class is typed in the client — transport, quota (429 with its structured message), HTTP status, parse — and mapped to its row of the exit-code contract.

## Receipts

```mermaid
flowchart LR
    subgraph session["one writer session (flock-serialized)"]
        APPEND["Append:<br/>stamp chain_id, seq, prev_hash<br/>hash = SHA-256(canonical JSON,<br/>hash field excluded)"]
    end
    BUF[("receipts.jsonl<br/>append-only, one JSON line per record,<br/>single write call per line")]
    ROT["rotation at the size cap:<br/>synced prefix drops first;<br/>oldest unsynced drop loudly;<br/>rewritten in place under the lock"]
    WM["sync watermark (config.toml)<br/>advances only after a<br/>successful upload batch"]
    SCAN["open: resume seq + prev_hash,<br/>repair torn tail<br/>(complete unended line accepted,<br/>torn fragment truncated and counted)"]
    VER["verify (offline):<br/>recompute every hash,<br/>check every link"]
    APPEND --> BUF
    BUF --> ROT
    BUF --> SCAN
    BUF --> VER
    BUF -->|"seq > watermark"| WM
```

A record carries: `type` (`receipt`), `chain_id` (pinned in config, **never regenerated** — a regenerated id plus a reset sequence would collide with the old chain on the server's dedupe key), `seq` (monotonic, per-chain; resumes from the buffer tail or the watermark after buffer loss, re-rooting at the genesis hash), `attempt` (per session+tool), `prev_hash`/`hash`, `receipt_id`, `time`, the identity block, the request representation (`request_digest`, `method`, `host`, `path`, `tool`, `arguments`), the verdict fields (`verdict`, `code`, `rule`, `reason`, `corrective_action`, `policy_version`, `policy_digest`), the additive `outcome`, the `shadow` flag, and `latency_ms`.

Receipt `code` values: `ok` · `policy_violation` · `shadow` · `not_configured` · `evaluator_unavailable` · `quota_exceeded` · `extraction_failed` · `malformed_input` · `internal`. Exit-0 rows record the rendered permission as the verdict; exit-2 rows record a deny with the failure code — internal failures are receipts, not exceptions.

**Canonical hashing** is pinned byte-for-byte: a domain prefix (`exgress.receipt.v1`), sorted object keys, numeric token preservation (no float reformatting), duplicate-key rejection, trailing-byte rejection, and exclusion of the `hash` field from its own computation. The identical discipline — and the identical golden-vector file — is shared with the Principia gateway that ingests these receipts, so a receipt verifies the same way everywhere. The composite request digest deliberately uses the canonicalizer **without** the receipt domain: a request digest and a receipt hash are different types, and the domain prefix marks receipt-hash preimages.

**Rotation bounds disk** without breaking the chain: it triggers lazily before the append that finds the file at the cap (16 MiB), drops the already-synced prefix first (uploads, not losses — tracked separately from losses), then the oldest unsynced records if they alone exceed the cap, counting every loss loudly in config where `status` surfaces it. Rotation rewrites the file in place under the session lock; if the rewrite itself fails, the chain resets honestly to the watermark and the loss is counted. A buffer whose tail sits below the watermark (external truncation or rollback) fails closed at open with a precise corruption error.

## Storage and state

| Path | Content |
|---|---|
| `~/.config/principia/config.toml` | The only state file besides the ledger: `chain_id`, `watermark_seq`, `dropped_receipts`, `sync_consented`, `organization`, `evaluator_base_url`, `buffer_path`, budgets. Flat TOML subset, written atomically, unknown keys preserved. A malformed file fails loud — the config gates enforcement posture. |
| `~/.local/share/principia/receipts.jsonl` | The receipt ledger (append-only). The one permitted data file. |
| `<buffer>.lock` | The writer-session lock. |

`chain_id` is generated on first use and never regenerated — not on rotation, buffer loss, or reinstall. `PRINCIPIA_CONFIG_PATH` and `PRINCIPIA_DATA_HOME` relocate the state for tests and non-standard installs; `PRINCIPIA_EVALUATOR_TOKEN` supplies the evaluator credential from the environment. Configurable network budgets are clamped on load — the overall budget to at most 8 s (connection to at most that) — so ordinary failures exit 2 well before any external process-level timeout could convert a slow evaluator into a proceed. A short or malformed credential is never fingerprinted or rendered; `status` shows fingerprints only.

## Concurrency

One writer session at a time: a `check` invocation holds an exclusive `flock` on the lock file from open to close, so parallel hook invocations serialize; rotation and append therefore never interleave. Readers (`status`, the scan used by the flush core) never take the lock and tolerate a torn trailing line. The hot path verifies chain **structure** (sequence contiguity, hash linkage, well-formed roots); full re-hash verification is the offline `verify` path, keeping hashing work off the per-call path.

## The sync core and consent

```mermaid
sequenceDiagram
    participant U as Uploader (control plane)
    participant F as flush core
    participant B as receipt buffer
    participant C as config watermark
    F->>B: read records with seq > watermark
    loop per batch, in order
        F->>U: POST batch
        U-->>F: ok
        F->>C: watermark = last seq in batch
    end
    Note over F,U: first failed batch stops the flush —<br/>watermark untouched, data retained
```

Uploads are batched and in sequence order, so the watermark stays a contiguous prefix of the chain. The watermark advances only after a successful batch — an unreachable backend never loses a receipt. The **consent gate** covers the first flush: the gate names how many records would upload (shadow receipts include extracted arguments), an explicit flag persists consent for scripted runs, and anything short of an affirmative answer aborts with the buffer untouched. Shadow-flagged records never leave the machine except through this consented flush.

## Coverage and status

`status` renders the operator's view: credential state (fingerprint only), org, the pinned policy **as the evaluator last stamped it** (learned from receipts — the server stamps `policy_version` and `policy_digest` onto every verdict), quota in its honest form (`429s observed: N` — there is no usage-reporting surface to read a remaining quota from), buffer size (records, bytes, unsynced, drops, torn-tail flag), and **coverage**: over the newest window of receipted calls, how many were *decided* (outcome `pass`, denies — always decided — and allows from evaluators that predate the outcome field), how many were *not-applicable*, how many ran not-configured/shadow, and how many failed. An installed pack that decides nothing shows up as not-applicable here instead of pretending — coverage is the silent-no-enforcement detector.

## Security posture

The CLI holds exactly one credential — the evaluator token — and renders it only as a fingerprint. Receipts and requests carry extracted arguments and digests only; URL userinfo is stripped from arguments and from error text alike. Shadow mode is honest: labeled, never blocking, strictly local. The plugin surface requests nothing ambient — one binary per hook call, no shell interpolation of tool-call content anywhere, and deleting the hook registrations is the entire uninstall: the binary and ledger remain but enforce and upload nothing.
