# OpenClaw support — Phase B implementation plan

*Status: draft v2, 2026-12-18 (uncommitted), after two subagent review rounds (accuracy + cold-start implementer simulation; every finding applied). Implementation handoff for the next agent: this document is the build spec. Read AGENTS.md and docs/cli-design.md (§9 exit-code table, §5 wire contracts) before starting; this doc assumes the phase-1 CLI on `main` (squash commit `4403946`) and does not restate it. Note: `docs/ARCHITECTURE.md` and `docs/local-agent-testing.md` live on the open docs PR — treat them as present.*

## 1. Context

`principia` is a single Go binary that governs AI-agent tool calls: parse a hook payload on stdin, extract the call's arguments per tool, obtain a verdict from the Principia evaluator, append a tamper-evident receipt to a local hash-chained ledger, and answer the hook — exit 0 with a decision JSON (allow/deny) or exit 2 (fail-closed block). The Claude Code **CLI door** is built and merged (PR #1); the Claude Code *plugin packaging* (`plugin/`, `.claude-plugin/marketplace.json`) is a separate, not-yet-built increment — do not look for it in the tree. See `docs/ARCHITECTURE.md` for the component map.

**OpenClaw** is an always-on personal-agent gateway (messaging channels, exec, browser, cron-scheduled agent runs). Its tool-call interception is an in-process plugin hook: `api.on("before_tool_call", handler)` in the Gateway process (JS/TS), returning `{ params?, block?, blockReason?, requireApproval? }`. Phase A (spike, 2026-12-17/18) verified the seam live and resolved the gating unknowns; findings: `/Volumes/Unix/workplace/principia/openclaw-principia-spike/FINDINGS.md`, full fixture: `capture.jsonl` (8 events) — local spike directory, **not** in this repo; this doc inlines the golden lines you need (§7) and the test fixtures are committed with the plugin (§5.4), so the spike is not a build dependency.

Phase B delivers OpenClaw support: one adapter plugin + minimal Go plumbing + tests + install docs. The guard-pack family for assistant tools (outbound-message, spend, exec guards) is **Phase C, out of scope**.

## 2. Phase-A facts this plan builds on (verified live + installed docs at `~/.openclaw/runtime/2026.12.14-release-*/lib/node_modules/openclaw/docs/`)

1. **Payload:** `before_tool_call` receives `event.toolName`, `event.params` (tool arguments **verbatim**), optional `event.toolKind`/`event.toolInputKind`/`event.derivedPaths` (host-derived target-path hints for file tools like `apply_patch`)/`event.runId`/`event.toolCallId`/`event.attemptId` (the last only for `exec_audit` subscribers), and context `ctx.agentId`, `ctx.sessionKey`, `ctx.sessionId`, `ctx.runId`, `ctx.trigger` (`"user"` / `"cron"` / `"memory"`; absent when the producer supplies none), optional `ctx.requester`, `ctx.abortSignal`.
2. **Identity stability:** `agentId` and `sessionKey` are stable; **cron-triggered runs carry `ctx.trigger: "cron"` and a dedicated session key embedding the job and run ids** (`agent:main:cron:<jobId>:run:<runId>`) — per-run receipt attribution for scheduled agents is free. `ctx.requester` is optional (absent on cron runs): "missing fields are unproven" — never require it.
3. **Deny surfacing:** return `{ block: true, blockReason }` — terminal, skips lower-priority handlers. `requireApproval` exists (typed resolution `allow-once / allow-always / deny / timeout / cancelled`) but is **not used in Phase B** (§9).
4. **Fail-closed host:** `before_tool_call`'s default timeout is 15 s and *"on thrown error or timeout → Block the … tool call"* (hook reference, per-handler defaults table). Thrown errors block too. Operator overrides exist (`hooks.timeouts.before_tool_call`); see §6 for the one install requirement this creates.
5. **Permissions/registration:** `before_tool_call` needs **no** conversation-access grant, and it is dispatched for every run origin (user, cron, heartbeat, memory flushes) with no opt-in — the `eligibleTriggers` option exists for `before_agent_reply` only and is not accepted by this hook, so there is nothing to configure; scheduled agents are gated by default. Omit `matcher` to gate all tools. Async handlers are fine for this hook (the return-synchronously rule applies only to the persistence hooks).
6. **Packaging:** local plugin = directory with `package.json` (field `"openclaw": { "extensions": ["./index.ts"] }`), `openclaw.plugin.json` (`id`, `activation.onStartup`, `configSchema`), `index.ts` exporting `definePluginEntry` from `openclaw/plugin-sdk/plugin-entry`; install with `openclaw plugins install --link ./openclaw-plugin --force --accept-capabilities` (all three flags verified), then `openclaw plugins enable principia-gate`. Plugin config is read as `api.pluginConfig` inside the registration closure. Schema `additionalProperties: false` rejects unknown keys; JSON-Schema `default` is **not** auto-applied — the code must default absent keys itself.

## 3. Scope

**In scope (Phase B):** Go host-identity plumbing (`--agent`, `--trigger`, extraction rows for OpenClaw tool names); the adapter plugin (`openclaw-plugin/`) + its tests + committed golden fixtures; install/configuration documentation; the E2E checklist (§8), including items gated on the starter-policy pinning run.

**Out of scope (explicitly):** guard-pack family for assistant tools (Phase C, sized from live receipts); ClawHub publishing; `requireApproval` mapping for quota; the trusted-tool-policy tier; repo CI for plugin tests (bun job is a follow-up; plugin tests run locally in v1).

**Decisions of record** (recommended defaults, reversible in review): the plugin lives in this repo as `openclaw-plugin/`; observe mode ships in v1; quota maps to hard block; the trigger claim ships; unknown OpenClaw tools extract as unclassified (§4.4) — never denied for lack of a table row.

## 4. Go changes

### 4.1 Host identity: `--agent` flag

**Signature change (required for feasibility):** `route()` in `cmd/principia/main.go` currently dispatches `case "check": return cli.RunCheck(stdin, stdout, stderr)` and discards post-`check` args. Change to `RunCheck(args []string, stdin io.Reader, stdout, stderr io.Writer)`, with `route()` forwarding `args[1:]`.

**Parsing and validation live INSIDE RunCheck, after `config.Load()` and before stdin read**, so a bad value reaches the §9 translation and lands as exit 2 + receipt `malformed_input` (a validation at the route layer would exit 2 with **no receipt** — route has no pipeline; that carve-out is reserved for unknown flags, below). Mechanism: funnel through `evaluate.Translate(evaluate.Input{MalformedStdin: err})`; the stderr wording will read `malformed hook input: invalid --agent value "…" (want lowercase slug)` — calm and accurate enough; do not add a new Translate field. Accept the flag from `PRINCIPIA_AGENT` (env, defined as `EnvAgent` in `internal/config`, following the `EnvEvaluatorToken` pattern) when the flag is absent; an invalid env value funnels identically. Validation regex: `^[a-z][a-z0-9-]{0,31}$`.

**Unknown flags** (`check --bogus`, `check --help`): a route-layer usage error, exit 2, **no receipt** — documented as the second receipt-less carve-out (config-unusable is the first; see `docs/ARCHITECTURE.md` §invariants). This path never occurs from the OpenClaw plugin (which sends exactly `--agent`/`--trigger`), and the adapter maps any exit 2 to a block, so fail-closed holds at the host layer regardless.

**Plumb into both** the evaluate request `identity.agent` (`buildEvaluateRequest`) and the receipt `Identity.Agent` (`receiptDraft`) — both already serialize the field; no wire/schema changes. Default remains `claude-code`.

**Tests:** extend `TestWireRequestFill` (internal/cli/check_test.go) to drive `RunCheck` with args: default (`claude-code` on the wire), explicit `--agent openclaw`, and an invalid value asserting exit 2 + receipt code `malformed_input` via `h.run`-style helpers (update the harness signatures accordingly).

### 4.2 Trigger claim

`check --trigger <value>` (env `PRINCIPIA_TRIGGER` / `EnvTrigger` when flag absent; absent everywhere = omit). **Validation is tolerate-and-strip, deliberately NOT fail-closed:** a known-value check against `{user, cron, heartbeat, memory}`; an unknown value strips the claim and proceeds — the trigger is metadata, and blocking calls over metadata contradicts the calm-failure posture (contrast §4.1, where the agent identity gates enforcement). Known values land in `identity.claims["trigger"]` (`buildEvaluateRequest`) and `Identity.Claims` (`receiptDraft`, currently unpopulated — new wiring). The OpenClaw plugin forwards `ctx.trigger` verbatim and unvalidated; a future host value degrades to claim-omission, never to a block. Tests: claim present/absent; unknown-value stripping.

### 4.3 New extraction rows (NORMATIVE — this was the review's critical catch)

`internal/extract/extract.go`'s `default` branch currently fails closed (`extraction_failed`) — correct for Claude Code, where the hook matcher and the table move together. **OpenClaw's hook gates every tool with no matcher, so an unrowed OpenClaw tool would deny 100 % of calls.** Therefore:

1. `extract.Input` gains a `Host string` field (`"claude-code"` default; the check adapter sets it from the `--agent` value).
2. **OpenClaw rows (normative):**

   | OpenClaw tool | Extraction |
   |---|---|
   | `exec` | unclassified: `Method: "EXEC"`, `Arguments: {}` — same shape as the Bash row; the command is digested, never shipped |
   | `web_fetch` | `Method: "FETCH"`, `{"url": <url>, "host": <url host>}` — captured params carry `{"url": …}` only; the existing WebFetch row's URL parsing already produces the host |
   | **any other tool** (default, `Host == "openclaw"`) | unclassified: `Method: "TOOL"` (new constant — additive to the R4-constant set), `Arguments: {}`, tool name preserved |

   Rationale: v1 ships unclassified-but-evaluated for everything without a captured payload shape — receipted, evaluated (not-applicable → allow), visible in coverage, and **privacy-safe** (assistant-tool params can carry message bodies; empty-args extraction digests, never ships). The Claude Code `default` branch stays fail-closed, unchanged. `apply_patch` (whose `derivedPaths` would feed path-guard) and `message` (recipient extraction for contact-allowlist packs) are Phase C rows — build them from *captured* payloads, not invented ones.
3. Digest, method constants, and tests: `TOOL` added to the golden method-constant pins; `web_fetch`'s OpenClaw golden uses url-only params; add extract tests for the host switch (unknown Claude Code tool still denies; unknown OpenClaw tool yields the unclassified row).

### 4.4 Unchanged — with two exceptions

`internal/evaluate` (client, translation), `internal/receipts`, `internal/hookspec` wire types, `internal/shadow`, `status` rendering, CI workflow — unchanged. `internal/config` gains only `EnvAgent`/`EnvTrigger` constants (§4.1/§4.2), following the `EnvEvaluatorToken` pattern. Receipts already carry `identity.agent`, so multi-host ledgers are distinguishable with no schema work.

## 5. The adapter plugin (`openclaw-plugin/`)

```
openclaw-plugin/
├── package.json          # { "name": "principia-gate", "version": "0.1.0", "type": "module",
│                         #   "openclaw": { "extensions": ["./index.ts"] } }
├── openclaw.plugin.json  # { "id": "principia-gate", "name": "Principia Gate",
│                         #   "activation": { "onStartup": true }, "configSchema": <§5.2> }
├── index.ts              # thin entry: reads api.pluginConfig, registers the hook,
│                         #   delegates to gate.ts (NO SDK import in gate.ts — see §5.4)
├── gate.ts               # pure module: canonical-stdin builder + subprocess runner +
│                         #   the §5.1 mapping. No OpenClaw imports — unit-testable standalone.
└── test/
    ├── gate.test.ts      # bun test
    ├── fake-api.ts       # hand-rolled fake { on(name, handler), pluginConfig, logger }
    ├── stub-principia.sh # stub binary driven by PRINCIPIA_STUB_MODE (§5.4)
    └── fixtures/capture-samples.jsonl   # committed golden lines (§7)
```

**SDK-import strategy (critical):** `bun test` cannot resolve `openclaw/plugin-sdk/plugin-entry` outside the Gateway process (the package exists only under `~/.openclaw/runtime/<ver>/…`, local plugins get no dependency installation, and the runtime's test helpers are not published exports). Hence the split: `gate.ts` is pure (no OpenClaw imports) and carries everything testable; `index.ts` is the only SDK-touching file and stays thin (config read + one `api.on` registration delegating to `gate.ts`). No `node_modules` scaffolding, no peerDependencies.

### 5.1 Handler contract (normative)

```ts
// index.ts
export default definePluginEntry({
  id: "principia-gate",
  register(api) {
    const cfg = resolveConfig(api.pluginConfig); // code-side defaults: timeoutMs 6000,
                                                 // observeMode false; see §5.2 guards
    api.on("before_tool_call", (event, ctx) =>
      runGate(cfg, event, ctx),                  // gate.ts — pure
    );
  },
});
```

`runGate` (gate.ts):

1. Build the canonical stdin: `{ session_id: ctx.sessionId, tool_name: event.toolName, tool_input: event.params ?? {}, cwd: cfg.workspaceDir, hook_event_name: "PreToolUse" }`.
2. Spawn `"<cfg.binaryPath>" check --agent openclaw [--trigger <ctx.trigger>]` — JSON on stdin, environment **inherited** (the token arrives via the Gateway env — §6), argv exact, deadline `cfg.timeoutMs` (default 6000), kill on expiry.
3. Map per the table. **Any anomaly** — spawn failure, timeout after kill, exit 0 with stdout that does not parse as a decision envelope, any non-{0,2} exit — is a BLOCK with the `evaluator_unavailable` wording.
4. On `ctx.abortSignal` (optional — guard for undefined): return `{ block: true, blockReason: "principia: call cancelled" }` — a cancelled call must not proceed un-evaluated.

| `principia check` result | Gate returns |
|---|---|
| exit 0, envelope `permissionDecision: "allow"` (quiet or guidance reason) | `undefined` — no decision; call proceeds |
| exit 0, `permissionDecision: "deny"` | `{ block: true, blockReason: <permissionDecisionReason verbatim — it already composes reason + corrective action> }` |
| exit 2 (check exits only 0 or 2) | `{ block: true, blockReason: <check's stderr line verbatim, trimmed — it already reads "principia: call blocked (<code>): <detail>"> }` |
| anomaly (any of step 3's list) | `{ block: true, blockReason: "principia: call blocked (evaluator_unavailable): decision unavailable" }` |

No `params` field is ever returned (a rewrite would trigger the host's trusted-policy re-evaluation — avoid entirely). `requireApproval` is never returned in v1.

**Observe mode** (`observeMode: true`): every branch first records a line, then a deny/anomaly returns `undefined` instead of the block. Line shape (JSONL, one per call): `{"ts":"<ISO>","tool":"<toolName>","decision":"allow|deny|block","code":"<receipt code or anomaly>","session":"<ctx.sessionId>"}`. Destination: `observeLogPath` when set (append), otherwise `api.logger.info` only — never both absent-and-silent: with `observeMode` on and no path, the logger carries the lines.

### 5.2 Plugin config schema

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["binaryPath", "workspaceDir"],
  "properties": {
    "binaryPath":    { "type": "string", "minLength": 1, "description": "absolute path to the principia binary" },
    "workspaceDir":  { "type": "string", "minLength": 1, "description": "absolute path to the gateway workspace dir (the canonical stdin's cwd)" },
    "timeoutMs":     { "type": "integer", "minimum": 1000, "maximum": 10000, "default": 6000 },
    "observeMode":   { "type": "boolean", "default": false, "description": "record decisions without blocking (adoption mode)" },
    "observeLogPath": { "type": "string", "description": "JSONL observe log; when absent, api.logger carries the lines" }
  }
}
```

**Runtime guards (fail-closed, deliberate, not accidents):** `binaryPath` or `workspaceDir` absent/empty at registration → log an `api.logger.error` naming the key and return a gate that blocks **every** call with `blockReason: "principia: misconfigured: <key> is required"`. `timeoutMs`/`observeMode`/`observeLogPath` are defaulted in code when absent (the host does not apply schema `default`s). No token, no secrets ever enter plugin config or logs: the plugin inherits the **gateway's** environment and `principia check` reads `PRINCIPIA_EVALUATOR_TOKEN` from it.

### 5.3 Config source notes

`cwd` for the canonical stdin comes from the `workspaceDir` **config key** (required) — `before_tool_call`'s ctx does not expose the workspace dir. The value is the gateway workspace (typically `~/.openclaw/workspace`); it feeds `extract`'s relative-path resolution (R14), so a wrong value turns relative-path calls into extraction failures — hence required-with-guard, not defaulted.

### 5.4 Plugin tests (`cd openclaw-plugin && bun test`)

- `gate.test.ts` uses `fake-api.ts` (hand-rolled `{ on, pluginConfig, logger }` — no SDK import, per §5's split) and `stub-principia.sh`, a stub selected via `pluginConfig.binaryPath` and driven by env `PRINCIPIA_STUB_MODE`: `allow` (emit exit-0 allow envelope) | `deny` (exit-0 deny envelope) | `fail` (exit 2 + stderr line) | `hang` (sleep past deadline) | `garbage` (exit 0, non-JSON stdout) | `crash` (exit 1). Tests set `timeoutMs: 1000` (schema minimum) so the hang case fits bun's default per-test timeout.
- Table tests = the 5.1 mapping rows, plus: params-verbatim passthrough (the spawned stdin's `tool_input` deep-equals `event.params`, numeric argument preserved as a token), abort-signal case, `observeMode` (denies become no-ops; JSONL lines assert the §5.1 shape), misconfiguration guards (missing `binaryPath`/`workspaceDir` → block-all with the misconfigured wording), and unknown OpenClaw tool names end-to-end through the mapping (gate → canonical stdin with `tool_name` preserved; the unclassified extraction itself is asserted on the Go side).
- **Committed golden fixtures:** `test/fixtures/capture-samples.jsonl` contains the full verbatim lines from the Phase-A capture — the exec line and the cron line are inlined in §7 below; copy the `web_fetch` and `dispatch_action` `before_tool_call` lines from `/Volumes/Unix/workplace/principia/openclaw-principia-spike/capture.jsonl` (lines 3–6) when implementing on the machine that has it; if the spike is gone, reconstruct from §7's shapes and mark the fixture file `# regenerated 2026-12-…` — the structural assertions (field names, trigger values, sessionKey shapes) are what the tests pin, not the id values. Note: the captured `web_fetch` params are `{"url": …}` only (no `host` — host is a Go-side extraction product).
- Supersedes the spike: these committed fixtures are the canonical record; `capture.jsonl` (which holds real command text) stays local and uncommitted.

## 6. Cold-start sequence + install docs (deliverable: `docs/openclaw-support.md`)

Document — and follow, in this order, for the E2E:

1. Build the binary to an absolute path: `go build -o ~/.local/bin/principia ./cmd/principia`.
2. Token on the Gateway process: set `PRINCIPIA_EVALUATOR_TOKEN` via the `env.vars` map in `~/.openclaw/openclaw.json` (note: `env.vars` only fills keys the process doesn't already have) or `~/.openclaw/.env`, then **restart the Gateway** — env applies at process start. Sanity: `echo '<hook json>' | PRINCIPIA_EVALUATOR_TOKEN=… ~/.local/bin/principia check` before wiring the host.
3. Install: `~/.openclaw/bin/openclaw plugins install --link ./openclaw-plugin --force --accept-capabilities` (the CLI is **not on PATH** — use `~/.openclaw/bin/openclaw`), then `plugins enable principia-gate`.
4. Configure: add `plugins.entries.principia-gate = { enabled: true, config: { binaryPath: "…", workspaceDir: "~/.openclaw/workspace" } }` to `~/.openclaw/openclaw.json`; `~/.openclaw/bin/openclaw plugins reload principia-gate` after code changes.
5. Host-timeout requirement: pin `hooks.timeouts.before_tool_call` (operator config) **≥ the plugin's `timeoutMs`** (a lower host timeout still blocks fail-closed, but silently truncates observe-mode recording).
6. Verify registration: `~/.openclaw/bin/openclaw plugins inspect principia-gate --runtime --json` → `typedHooks` includes `before_tool_call`.
7. Then the E2E checklist (§8).

`docs/openclaw-support.md` content: the above as the install path; what is enforced vs. unclassified (the honest-coverage framing: OpenClaw tools beyond `exec`/`web_fetch` are receipted + evaluated + visible in coverage, unclassified → not-applicable → allow until pack rows exist); scheduled-agent notes (cron session attribution, trigger claim); observe-mode adoption path; triage table (401 / deadline / binary-missing / misconfigured wording → fixes); the answers to §11's open questions once verified.

Also update `docs/local-agent-testing.md`: add a host-pointer line near its step-5 triage table (that doc has no host list today — do not invent one; add the line) referencing `openclaw-support.md`.

## 7. Golden fixture lines (verbatim; commit these in `test/fixtures/capture-samples.jsonl`)

```json
{"ts":"2026-12-18T08:02:24.180Z","hook":"before_tool_call","toolName":"exec","params":{"command":"echo principia-spike-exec-ok","title":"Echo principia spike check"},"runId":"45e77405-a4eb-47da-aeb1-5670ec4569b2","toolCallId":"call-8fb4cecf-9ee2-46df-92be-515486de7b46-11|fc_cca5a98f-8c5a-945f-bc9c-297a369748f7_0","ctx":{"agentId":"main","sessionKey":"agent:main:main","sessionId":"afbc254c-0b22-4644-8b45-84983dc9794f","runId":"45e77405-a4eb-47da-aeb1-5670ec4569b2","trigger":"user","requester":{"senderIsOwner":true}}}
{"ts":"2026-12-18T08:06:28.276Z","hook":"before_tool_call","toolName":"exec","params":{"command":"echo principia-spike-cron-ok","title":"Run principia spike echo"},"runId":"766d5f40-64b5-4499-9ddc-d4be3c337c17","toolCallId":"call-44a3a640-24fd-4854-888f-b626446746a6-0|fc_cf29c28f-78d1-9ecd-97cc-611597c09144_0","ctx":{"agentId":"main","sessionKey":"agent:main:cron:a1e09fd4-ea54-4307-a146-2372c0ecb2ee:run:520a834e-39f7-4f8f-8360-09787b8448c1","sessionId":"520a834e-39f7-4f8f-8360-09787b8448c1","runId":"766d5f40-64b5-4499-9ddc-d4be3c337c17","trigger":"cron"}}
```

(The `web_fetch` and `dispatch_action` lines: copy from `capture.jsonl` lines 3–6 per §5.4; their structural shape — `{"url": …}` params, no `requester` on cron — is pinned by the tests, not the id values.)

## 8. E2E checklist (live Gateway, after §6's cold start)

1. **Allow path:** normal exec/web_fetch call → proceeds; receipt lands with `identity.agent: "openclaw"` (and `claims.trigger` when present).
2. **Deny rendered to the model:** with a pinned policy that blocks a targeted call → the tool call is refused and the agent narrates reason + corrective action. **GATED on the starter-policy pinning run** (step 7 of `docs/local-agent-testing.md` — run it first; write the pinning runbook from it).
3. **Kill-the-binary equivalent:** move/rename the binary → next call blocks with `evaluator_unavailable` wording → restore → recovers.
4. **Hang audit:** SIGSTOP the binary → the adapter deadline fires → block (never proceed).
5. **Scheduled enforcement:** one-shot cron job (`~/.openclaw/bin/openclaw cron add --at <time> --tz <IANA> --no-deliver --message "…"`) under a denying policy → blocked; receipt carries `trigger: "cron"` + the cron session key.
6. **Observe mode:** enabled → receipts still flow (check always writes them); deny/anomaly no longer block; observe lines appear in `observeLogPath` or the gateway log.
7. **Latency sanity:** the gate adds tens of ms (subprocess) + the network verdict on ordinary calls — far inside the 15 s host budget.

## 9. Deferred decisions (recorded, not built)

Quota (`429`) → `requireApproval` hold-for-human instead of hard block; trusted-tool-policy tier (`contracts.trustedToolPolicies` — runs before ordinary hooks; hardening pass later); ClawHub publishing; repo CI bun job for plugin tests; Phase C pack family (outbound-message/spend/exec guards — build rows from *captured* payloads, including `apply_patch` via `derivedPaths` and `message` recipient extraction); per-agent gating (`ctx.agentId` — v1 gates all agents identically).

## 10. Branch/PR structure and acceptance criteria

Branch `feat/openclaw-adapter` off `main` (not off the docs branch). Commits: (1) Go plumbing + tests; (2) `openclaw-plugin/` + tests + fixtures; (3) docs (`openclaw-support.md`, testing-guide pointer line). One PR, squash-merge per repo convention; the body lists each §8 item's pass/gated status explicitly (gated ≠ skipped silently).

**Acceptance:** `go build ./... && go vet ./... && gofmt -l .` clean; `go test -race -count=1 ./...` green with the new `--agent`/`--trigger`/extraction-host tests; `cd openclaw-plugin && bun test` green; plugin installed on the live Gateway with §8-1/3/4/6/7 passing; §8-2/5 recorded as gated-on-pinning until that run happens. Review focus per AGENTS.md: fail-closed completeness of the mapping (no non-allow decision returns `undefined` outside observe mode), subprocess hygiene (deadline kill, spawn failure), token never in plugin config/logs, observe mode defaulting false, and the extraction host-switch (unknown Claude Code tool still denies).

## 11. Risks / open review questions

1. **Agent self-disable:** whether the model's own exec calls could disable the plugin is governed by OpenClaw's exec approval policy — verify in the E2E and record the answer in `docs/openclaw-support.md`.
2. **Worker admission capability:** remote-worker tools consult the Gateway for gate decisions; older workers fall back to deny-only (denies stay denies). Verify the local runtime reports the capability; record it.
3. **`blockReason` transcript UX:** Phase A verified the contract; E2E-2 confirms the model sees and narrates it.
