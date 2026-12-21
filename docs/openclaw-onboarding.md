# Onboarding: Principia for OpenClaw — install, observe, enforce

*Status: 2026-12-19. Companion to [local-agent-testing.md](./local-agent-testing.md) (the Claude Code journey — same account, same credentials, same ledger) and [openclaw-support.md](./openclaw-support.md) (the operations reference: full triage table, honest-coverage detail, E2E status). This guide is the actual first-time user journey for the OpenClaw gateway.*

**Know this before you start:** everything through step 9 is fully self-serve and ends in a useful posture — every OpenClaw tool call receipted, observed, and fail-closed, with nothing blocked. **One step is operator-assisted today** — pinning the starter policy (step 10) — because the pack-selection command (`principia packs`) isn't built yet. Steps 1–9 are worth doing even if you stop there: you get the receipt ledger and the observe-mode record either way, and enforcement begins on the next call after a pin exists.

**Time budget:** ~20 minutes to the end of step 9. OpenClaw must already be installed and running (`~/.openclaw/` exists, the Gateway starts). You'll restart the Gateway once (step 4) — do it between agent runs, not mid-run.

---

## Part 1 — Setup, as a new user

### 0. Prerequisites

- Go 1.27.4 (`go version`) and a running OpenClaw Gateway with its CLI at `~/.openclaw/bin/openclaw`
- A browser, for the portal
- The repo is **private during development**: if `git clone` fails at step 3, request access to `mgowtam/principia-agent-kit` first
- Your OpenClaw workspace (default `~/.openclaw/workspace`)

### 1. Create your account (this creates your org)

1. Open [https://app.principiaos.com](https://app.principiaos.com) in a private window and **sign up** with a dedicated email — e.g. `you+demo@…`. On first sign-in your workspace is provisioned automatically: an org is created and you are its admin. No manual org setup.
2. You land on the portal overview. This org is the tenancy every verdict and receipt belongs to.

*Already using Principia with Claude Code? Skip to step 2b — same org, same ledger. Receipts from both hosts land in one local ledger, distinguishable by `identity.agent` (`claude-code` vs `openclaw`), and one `principia status` covers both.*

### 2. Get your credentials

**2a. Portal API token.** In the portal, open the **API Tokens** page and create a token, picking the **`admin` role** — the dropdown defaults to `service`, and the evaluator-token call in 2b refuses `service` tokens with a 403. The portal shows the token once; only its hash is stored server-side. This `cpk_…` token is used only from your shell — the mint in 2b and, later, the step-10 pinning calls — never by the running CLI or the gateway.

**2b. Evaluator token (the one interim API call).** The `evt_…` token is what every governed tool call presents. Until the `principia login` flow absorbs this step, it is minted via one API call:

```sh
curl -X POST https://principia-api-production.up.railway.app/api/v1/evaluator-tokens \
  -H "Authorization: Bearer cpk_…"        # the admin token from 2a
```

The response carries `"token": "evt_…"` (shown once — save it now) and an `"organization": "org-…"` field — note that value; it's the only place your org id is surfaced today. Keep both credentials out of any file that could be committed. The token is 93 characters (`evt_<24hex>_<64hex>`) — copy it whole: the 28-character id-only head looks deceptively complete but 401s at the evaluator.

### 3. Build the CLI

```sh
git clone https://github.com/mgowtam/principia-agent-kit && cd principia-agent-kit   # private: see step 0
mkdir -p ~/.local/bin
go build -o ~/.local/bin/principia ./cmd/principia
~/.local/bin/principia version                                        # sanity
```

**Note the absolute path** — the plugin config in step 5 uses it, which sidesteps the "works in my shell, not in the gateway" PATH failure mode. State lands at `~/.config/principia/config.toml` (holding the receipt-chain's stable machine id, generated on first run, never regenerated) and `~/.local/share/principia/receipts.jsonl` (the receipt ledger — the same ledger Claude Code writes, if you run both). Optionally add `organization = "org-…"` (the value from 2b) so receipts carry your org id; tenancy comes from the token either way.

### 4. Give the Gateway the evaluator token, then restart it

The plugin never holds a credential: every tool-call check runs as a subprocess that inherits the **Gateway's** environment and reads `PRINCIPIA_EVALUATOR_TOKEN` from it. So the token goes on the Gateway process, not in any plugin config:

```json5
// ~/.openclaw/openclaw.json — top level
"env": { "vars": { "PRINCIPIA_EVALUATOR_TOKEN": "evt_…" } }
```

(`env.vars` only fills keys the process doesn't already have; `~/.openclaw/.env` works too.) Then **restart the Gateway** — env applies at process start, not on reload.

Sanity-check the token before wiring the host — a good token prints the **not-configured guidance allow** (an allow JSON whose reason starts "no policy pack is pinned yet…"), a bogus token prints the 401 block:

```sh
echo '{"session_id":"sanity","tool_name":"exec","tool_input":{},"hook_event_name":"PreToolUse"}' \
  | PRINCIPIA_EVALUATOR_TOKEN=evt_… ~/.local/bin/principia check --agent openclaw
# good: {"hookSpecificOutput":{…"permissionDecision":"allow"…}}   (nothing pinned yet — guidance)
# bogus: principia: call blocked (evaluator_unavailable): evaluator returned HTTP 401
```

(The guidance reason's "run /principia:packs" advice is a Claude Code slash-command placeholder — ignore it; pinning is step 10. And note the distinction: *no token at all* would print the shadow-mode allow instead — a different guidance text and a `shadow` receipt. Neither leaves the machine.)

`--agent openclaw` matters here: without it the payload takes the Claude Code extraction table, where `exec` is denied locally as unclassifiable before the token is ever consulted.

### 5. Install, configure, then enable the plugin

Install first (this loads nothing yet):

```sh
~/.openclaw/bin/openclaw plugins install \
  --link /absolute/path/to/principia-agent-kit/openclaw-plugin \
  --force --accept-capabilities
```

`--link` means the Gateway loads the directory in place — after pulling repo updates, `go build` (step 3) + `plugins reload principia-gate` is the whole upgrade. **Then** configure it in `~/.openclaw/openclaw.json` (under `plugins.entries`), **starting in observe mode**:

```json5
"plugins": {
  "entries": {
    "principia-gate": {
      "enabled": true,
      "config": {
        "binaryPath": "/Users/you/.local/bin/principia",              // absolute, from step 3
        "workspaceDir": "/Users/you/.openclaw/workspace",             // absolute — the Gateway workspace
        "observeMode": true,                                          // record everything, block nothing (yet)
        "observeLogPath": "/Users/you/.local/share/principia/observe.jsonl"   // optional; omit → gateway log
      }
    }
  }
}
```

Write the paths **fully expanded** — the plugin passes each value verbatim to the OS (no `~` expansion, no directory creation), so a tilde path would silently break relative-path resolution and observe recording. Create the observe-log directory if it doesn't exist (`mkdir -p ~/.local/share/principia`). `binaryPath` and `workspaceDir` are required — if either is missing the plugin logs an error and blocks every call with `principia: misconfigured: <key> is required`, rather than guessing. That guard is also why enabling comes *after* configuring: `plugins enable` applies to the live gateway immediately, and a gate enabled without its config would block every call until you fix it.

Then enable, load, and verify:

```sh
~/.openclaw/bin/openclaw plugins enable principia-gate
~/.openclaw/bin/openclaw plugins reload principia-gate
~/.openclaw/bin/openclaw plugins inspect principia-gate --runtime --json | grep -o before_tool_call
```

That last command must find `before_tool_call` — the hook that gates every tool call (no matcher, all run origins: user, cron, heartbeat). If it doesn't, stop and check `plugins list` before continuing.

### 6. First governed session (observe mode — nothing blocks, everything records)

Use the gateway normally: ask the agent to run a command (`exec`) and fetch a page (`web_fetch`). Every call **proceeds** — you just changed nothing about behavior. Two records landed per call:

- **A receipt** in the local ledger — `~/.local/bin/principia status` shows the coverage; `tail -2 ~/.local/share/principia/receipts.jsonl` shows lines with `"agent":"openclaw"`, the tool, and the verdict code.
- **An observe line** in `observeLogPath` (or the gateway log, if you omitted the path), one JSONL line per call:

  ```json
  {"ts":"…","tool":"exec","decision":"allow","code":"not_configured","session":"…"}
  ```

`code` is the receipt's code when a receipt exists — `not_configured` (keyed, nothing pinned yet), `shadow` (no token), `ok` (a policy allowed it), `policy_violation` (a policy denied it), `quota_exceeded` / `evaluator_unavailable` (the fail-closed failure postures). Two codes appear in observe lines only, with no receipt: `cancelled` (the call was aborted mid-flight) and `misconfigured` (the plugin lacks required config) — both are gate-side blocks decided before the CLI ever runs.

**What principia can and cannot classify yet** (the honest boundary — full table in [openclaw-support.md](./openclaw-support.md)): `exec` is receipted with the command **digested, never shipped**; `web_fetch` sends the URL + host (credentials in URLs stripped); every other OpenClaw tool (`message`, `apply_patch`, browser tools, …) is receipted + evaluated as unclassified — visible in coverage, allowed until the Phase-C pack rows exist. Never denied for lack of a rule.

Live with this for a day or two. The observe log is your preview of exactly what enforcement *would* have blocked.

### 7. Flip enforcement on

When the record looks sane, set `"observeMode": false` in the config block and `plugins reload principia-gate`. The minute-one posture is **calm, not blocks**: with a token but nothing pinned, every call is still allowed — receipts carry code `not_configured` and rule `no_policy_pinned`. That's deliberate: guidance until a policy exists, never per-call deny-noise. Real denies begin at step 10, when a policy exists to deny with.

*Why observe-first: enforcement that starts as silence-then-denies is adoption poison. You've now seen the would-have-happened record before anything could block you.*

### 8. The kill-the-binary check (fail-closed, live)

With enforcement on (step 7), mid-session:

```sh
mv ~/.local/bin/principia /tmp/principia.bak
```

→ the agent's next tool call must **block**, with the plugin's calm anomaly wording: `principia: call blocked (evaluator_unavailable): decision unavailable`. A missing enforcer must never mean "proceed". Restore:

```sh
mv /tmp/principia.bak ~/.local/bin/principia
```

→ the session recovers on the next call. **If anything proceeds while the binary is gone, that is a P0 — stop and report it.** (Same test, observe mode still on: the call proceeds but the `evaluator_unavailable` line is recorded — that's observe mode working as designed, which is why this check belongs after step 7.)

### 9. Scheduled agents are gated by default (the cron check)

OpenClaw cron runs go through the same gate — no opt-in exists or is needed. Verify attribution with a one-shot job (it fires ~20 minutes after you add it — come back and check the ledger then):

```sh
~/.openclaw/bin/openclaw cron add \
  --at "20m" --tz America/Los_Angeles \
  --no-deliver --delete-after-run \
  --message "Run one harmless exec: echo hello from a scheduled run"
```

When it fires (with `--no-deliver` nothing visibly happens — the evidence is the record), its receipt carries `"trigger":"cron"` inside `identity.claims` and a per-run session id (the run-scoped id embedded in the cron session key) — per-run attribution for scheduled agents, free. (`ctx.requester` is absent on cron runs by design; nothing in the pipeline requires it.)

### 10. Pin the starter policy (the one operator-assisted step)

Same as the Claude Code guide's step 7: until `principia packs` exists, pinning goes through the control-plane API (`POST /api/v1/policy-sets/{version}:approve` → `:pin` with your `cpk_` token) — coordinate it. After the pin **enforcement begins on the next call** (no restart): a targeted call is refused before it runs, and the agent receives the policy's reason + corrective action as its block explanation — it will narrate both back to you. The rule id lands in the receipt (`policy_violation`).

### 11. The morning-after review

- `~/.local/bin/principia status` — coverage counts (decided / not-applicable / not-configured / failed), quota 429s, dropped receipts.
- `tail ~/.local/share/principia/receipts.jsonl` — the per-call evidence: tool, method, verdict, code, rule, latency.
- The observe log — the adoption record from step 6.

Receipts stay local, full stop — upload (`principia sync`) is a future increment, so nothing ever leaves the machine today.

### 12. Uninstall

```sh
~/.openclaw/bin/openclaw plugins uninstall principia-gate
```

Then remove the `env.vars` token and the `plugins.entries.principia-gate` block from `~/.openclaw/openclaw.json` and restart the Gateway. That's the whole uninstall — the gateway keeps no ambient permissions. The CLI's local state (`~/.config/principia/`, `~/.local/share/principia/`) remains unless you delete it; delete those two directories to purge the ledger.

## Part 2 — What principia sees from OpenClaw (and what it never sees)

Per tool call, the plugin hands the local CLI the tool name and the call's arguments **verbatim over a local pipe**; the CLI extracts, and **only extracted arguments + digests ever leave the machine**, only to the evaluator, only with your `evt_` token:

| Tool | Leaves the machine | Never leaves |
|---|---|---|
| `exec` | nothing (a shape digest) | the command text |
| `web_fetch` | the URL + host (userinfo stripped) | page content, credentials in URLs |
| everything else | nothing (a shape digest; tool name preserved) | message bodies, file contents, all params |

The receipt chain is tamper-evident and local-first. No shell ever interpolates tool-call content. The token lives in the Gateway env — never in plugin config, argv, or logs.

## Config quick-reference

| Key | Required | Default | Notes |
|---|---|---|---|
| `binaryPath` | yes | — | absolute path to the binary; missing → block-all with `misconfigured` wording |
| `workspaceDir` | yes | — | the Gateway workspace (`~/.openclaw/workspace`), absolute; wrong value → relative paths silently resolve against the wrong root |
| `timeoutMs` | no | `6000` | clamped to 1000–10000; keep the host's `hooks.timeouts.before_tool_call` **≥ this** (a lower host timeout still blocks fail-closed, but truncates observe recording) |
| `observeMode` | no | `false` | `true` = record-and-proceed for denies/anomalies; exit-2 failures (quota, unreachable, malformed) and cancelled/misconfigured still block |
| `observeLogPath` | no | gateway log | JSONL, appended |

## Triage (the brick causes)

| Symptom | Cause | Fix |
|---|---|---|
| `principia: misconfigured: <key> is required` blocking everything | required config key absent/empty | add the key, `plugins reload principia-gate` |
| `…evaluator returned HTTP 401` in the block line | token typo'd/revoked on the Gateway env | re-mint (2b), update `env.vars`, **restart the Gateway** |
| `principia: call blocked (evaluator_unavailable): decision unavailable` on every call | binary path wrong or not executable | absolute path from step 3 in `binaryPath`; run the step-4 sanity pipe |
| `…context deadline exceeded` | evaluator unreachable/cold | retry once; check [eval.principiaos.com](https://eval.principiaos.com)/health |
| calls hang ~6 s then block | evaluator slower than `timeoutMs` | raise `timeoutMs` (≤ 10000) and the host's `before_tool_call` timeout to match |

The full table (observe-mode gaps, reload staleness) lives in [openclaw-support.md](./openclaw-support.md).

## Notes

- The plugin and the Claude Code hook share one binary, one ledger, one `status`. Hosts never cross-contaminate: `identity.agent` says who, `identity.claims.trigger` says what kind of run.
- OpenClaw updated itself? `plugins inspect principia-gate --runtime --json` should still show `before_tool_call`; if a runtime upgrade dropped the link, re-run the step-5 install (config survives).
- The gateway's own exec-approval policy governs whether the *model's* `exec` calls can touch the plugin config — the Principia gate is a second, independent layer, not a replacement for host permissions.
