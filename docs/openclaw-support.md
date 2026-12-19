# OpenClaw support — install + operations (phase B)

*Status: shipped 2026-12-18 on `feat/openclaw-adapter`. Build spec: [openclaw-phase-b.md](./openclaw-phase-b.md). First time setting up? Follow [openclaw-onboarding.md](./openclaw-onboarding.md) — the step-by-step user journey (this doc is the operations reference beneath it). The Claude Code door is [local-agent-testing.md](./local-agent-testing.md).*

`principia-gate` is an [OpenClaw](https://openclaw.ai) plugin that governs the gateway's tool calls with the same pipeline the Claude Code hook uses: every `before_tool_call` event is turned into the canonical hook stdin, fed to `principia check --agent openclaw`, and mapped back — allow (no decision), deny (block with the policy reason verbatim), exit 2 or any anomaly (block, fail-closed). The receipt lands in the same local ledger with `identity.agent: "openclaw"`, so one `principia status` covers both hosts and multi-host ledgers are distinguishable with no schema work.

## What is enforced vs. unclassified (honest coverage)

OpenClaw's hook is matcher-free — it gates **every** tool, so the extraction table cannot fail closed on an unrowed tool the way the Claude Code table does (the two move together there; here they can't). Phase B therefore ships two table differences, normative in the build spec §4.3:

| OpenClaw tool | Extraction | Enforced? |
|---|---|---|
| `exec` | unclassified `EXEC`, `{}` — the command is digested, never shipped | evaluated; pack rows Phase C |
| `web_fetch` | `FETCH` — `{"url", "host"}` via the shared URL row (userinfo stripped) | evaluated; egress-guard row Phase C |
| any other tool (`message`, `apply_patch`, `dispatch_action`, browser tools, …) | unclassified `TOOL`, `{}` — tool name preserved | receipted + evaluated (not-applicable → allow) + visible in coverage |

"Unclassified" is the same posture as Claude Code's Bash row: the call is receipted and sent to the evaluator, packs that don't bind the tool return not-applicable, and the honest outcome until the Phase-C pack family (outbound-message, spend, exec, `apply_patch` path-guards built from *captured* payloads) exists is **allow**. Unknown tools are **never denied for lack of a table row** — that denial would be 100% of an OpenClaw gateway's calls.

## Install (cold start, in this order)

1. **Build the binary** to an absolute path:

   ```sh
   go build -o ~/.local/bin/principia ./cmd/principia
   ```

2. **Token on the Gateway process** — `principia check` reads `PRINCIPIA_EVALUATOR_TOKEN` from its inherited environment, and the plugin inherits the Gateway's env. Set it via the `env.vars` map in `~/.openclaw/openclaw.json` (note: `env.vars` only fills keys the process doesn't already have) or `~/.openclaw/.env`, then **restart the Gateway** — env applies at process start. Sanity before wiring the host:

   ```sh
   echo '{"session_id":"s","tool_name":"exec","tool_input":{},"hook_event_name":"PreToolUse"}' \
     | PRINCIPIA_EVALUATOR_TOKEN=evt_… ~/.local/bin/principia check --agent openclaw
   ```

   A bogus token surfaces as exit 2 with `principia: call blocked (evaluator_unavailable): evaluator returned HTTP 401` — the token check working. Without the token at all the same pipe prints the shadow allow (and `--agent openclaw` matters: without it, `exec` hits the Claude Code table's fail-closed extraction deny before the token is ever consulted).

3. **Install the plugin** (the CLI is not on PATH — use the full path; all three flags verified in phase A):

   ```sh
   ~/.openclaw/bin/openclaw plugins install --link ./openclaw-plugin --force --accept-capabilities
   ~/.openclaw/bin/openclaw plugins enable principia-gate
   ```

4. **Configure** — `binaryPath` and `workspaceDir` are required (the schema rejects unknown keys; `default`s in the schema are NOT auto-applied, the code defaults `timeoutMs`/`observeMode` itself):

   ```json5
   // ~/.openclaw/openclaw.json
   "plugins": {
     "entries": {
       "principia-gate": {
         "enabled": true,
         "config": {
           "binaryPath": "/Users/you/.local/bin/principia",
           "workspaceDir": "~/.openclaw/workspace",
           // optional: "timeoutMs": 6000, "observeMode": false,
           // "observeLogPath": "~/.local/share/principia/observe.jsonl"
         }
       }
     }
   }
   ```

   `~/.openclaw/bin/openclaw plugins reload principia-gate` after code changes. `workspaceDir` is the canonical stdin's `cwd` — `before_tool_call`'s ctx does not expose the workspace dir, and the value feeds extract's relative-path resolution (R14), so a wrong value turns relative-path file calls into extraction failures; hence required-with-guard, not defaulted.

5. **Host-timeout requirement**: pin `hooks.timeouts.before_tool_call` (operator config, default 15 s) **≥ the plugin's `timeoutMs`** (default 6000). A lower host timeout still blocks fail-closed, but silently truncates observe-mode recording.

6. **Verify registration**:

   ```sh
   ~/.openclaw/bin/openclaw plugins inspect principia-gate --runtime --json
   ```

   → `typedHooks` includes `before_tool_call`. `before_tool_call` needs no conversation-access grant and is dispatched for every run origin (user, cron, heartbeat, memory flushes) with no opt-in — scheduled agents are gated by default.

## Scheduled agents (cron) — free per-run attribution

Cron-triggered runs carry `ctx.trigger: "cron"` and a dedicated session key embedding the job and run ids (`agent:main:cron:<jobId>:run:<runId>`; the session id IS the run-scoped id). The plugin forwards both: the receipt lands with `identity.claims.trigger: "cron"` and the cron session id, so a scheduled agent's calls attribute per-run with no extra plumbing. `ctx.requester` is absent on cron runs — "missing fields are unproven", nothing in the pipeline requires it. The trigger value is forwarded verbatim and unvalidated by the plugin; the CLI tolerates-and-strips unknown values into claim-omission (metadata never blocks), so a future host trigger value degrades gracefully.

## Observe mode (the adoption path)

`observeMode: true` inverts nothing about enforcement plumbing — `principia check` always runs and always writes its receipt — it only relaxes the **return** for the §5.1 policy-verdict rows: a deny, or a gate anomaly (spawn failure, deadline kill, unparseable envelope, non-{0,2} exit), is recorded, then returns no decision, and the call proceeds. Every call writes one JSONL line:

```json
{"ts":"2026-12-18T08:02:24.180Z","tool":"exec","decision":"deny","code":"policy_violation","session":"520a834e-…"}
```

`code` is the receipt code where the gate can know it: parsed from check's stderr line on exit-2 blocks, derived from the deny-reason prefixes (`policy_violation` / `extraction_failed`) and the allow-reason prefixes (`ok` / `shadow` / `not_configured`) elsewhere, `evaluator_unavailable` on anomalies, `cancelled` on aborts. These prefixes are stable renders of `internal/evaluate` + `internal/shadow` (pinned by Go tests); if the Go renders change, `allowCode`/`denyCode` in `gate.ts` change with them. Destination: `observeLogPath` (append) when set, otherwise the gateway logger — never both absent and silent. Three kinds of block survive observe mode on purpose, because they are not policy verdicts to trial: a cancelled call (must not proceed un-evaluated), a misconfigured gate (a broken installation), and every exit-2 fail-closed row — quota, unreachable evaluator, malformed input, internal fault — enforcement posture, not adoption feedback.

Read the lines until the deny rate looks sane, then flip `observeMode` off — enforcement begins on the next call.

## Triage

| Symptom | Cause | Fix |
|---|---|---|
| `principia: call blocked (evaluator_unavailable): decision unavailable` on every call | binary missing/not executable at `binaryPath`, or check exiting ≠ {0,2} | fix `binaryPath` (absolute path), re-run the step-2 sanity pipe |
| `…evaluator returned HTTP 401` in the block line | evaluator token typo'd/revoked on the Gateway env | re-mint, update `env.vars`/`.env`, restart the Gateway |
| `…context deadline exceeded` in the block line | evaluator unreachable/cold | retry once; check the evaluator health endpoint |
| `principia: misconfigured: <key> is required` blocking everything | `binaryPath`/`workspaceDir` absent or empty in the plugin config | add the key(s); `plugins reload principia-gate` |
| decisions hang ~`timeoutMs` then block | evaluator slow past the plugin deadline | raise `timeoutMs` (≤ 10000) AND the host's `hooks.timeouts.before_tool_call` to match |
| observe lines missing | `observeMode` on but Gateway env/config stale, or the host timeout truncates recording | `plugins reload`; honor step 5 |
| a deny never surfaces | observe mode still on | flip `observeMode` off |

## E2E verification status (the §8 checklist)

Run against a live Gateway, in this order, after the install steps above:

| # | Item | Status |
|---|---|---|
| 1 | Allow path: receipt carries `identity.agent: "openclaw"` (+ `claims.trigger` when present) | **pending live run** — unit-covered (bun + Go wire tests) |
| 2 | Deny rendered to the model (agent narrates reason + corrective action) | **gated on the starter-policy pinning run** (step 7 of local-agent-testing.md — run it first) |
| 3 | Kill-the-binary: block with `evaluator_unavailable`, restore, recover | **pending live run** — covered by the spawn-failure bun test |
| 4 | Hang audit (SIGSTOP/deadline): block, never proceed | **pending live run** — covered by the deadline group-kill bun test |
| 5 | Scheduled enforcement under a denying policy: `trigger: "cron"` receipt | **gated on the pinning run** — attribution facts live-verified in phase A |
| 6 | Observe mode: receipts flow, deny/anomaly no longer block, lines land | **pending live run** — covered by bun tests |
| 7 | Latency sanity: subprocess + network verdict far inside the 15 s host budget | **pending live run** — budgets: plugin deadline 6 s default, CLI internal 2 s/5 s |

Open questions from the build spec §11, to answer here once the E2E runs: (a) whether the model's own `exec` calls could disable the plugin is governed by OpenClaw's exec approval policy — record the observed behavior; (b) whether the local runtime reports the remote-worker admission capability (older workers fall back to deny-only — denies stay denies); (c) `blockReason` transcript UX confirmation from E2E-2.

## Deferred (recorded, not built)

Quota → `requireApproval` hold-for-human (v1 maps it to hard block); ClawHub publishing; repo CI bun job for the plugin tests (they run locally in v1: `cd openclaw-plugin && bun test`); the Phase-C pack family; per-agent gating via `ctx.agentId` (v1 gates all agents identically); the trusted-tool-policy tier.
