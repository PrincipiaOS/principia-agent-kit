# Local agent testing — setup guide + demo use case

*Status: 2026-12-18 (merged on main). The Claude Code journey: sign up → get credentials → install → configure → run a governed agent session. The OpenClaw counterpart is [openclaw-onboarding.md](./openclaw-onboarding.md) — same account, same credentials, same ledger; [openclaw-support.md](./openclaw-support.md) is its operations reference. The build contract behind both is [cli-design.md](./cli-design.md).*

**Know this before you start:** 90% of this guide is fully self-serve. **One step is operator-assisted today** — pinning the starter policy (step 7) — because the pack-selection command (`principia packs`) isn't built yet. Steps 1–6 (account, credentials, install, wiring, shadow/kindness checks, the kill test) need nobody but you, and are worth doing even if you stop there. Two other seams are interim and labeled: the evaluator token is minted via one API call until the `principia login` flow absorbs it, and the token lives in a local, gitignored settings file until the keychain arrives with `login`.

---

## Part 1 — Setup, as a new user

### 0. Prerequisites

- Go 1.27.4 (`go version`) and Claude Code CLI
- A browser, for the portal
- The repo is **private during development**: if `git clone` fails at step 3, request access to `mgowtam/principia-agent-kit` first
- Budget ~15 minutes if you stop at step 6; ~30 with the pinning step coordinated

### 1. Create your account (this creates your org)

1. Open [https://app.principiaos.com](https://app.principiaos.com) in a private window (so the demo org doesn't share your existing session) and **sign up** with a dedicated email — e.g. `you+demo@…`. On first sign-in your workspace is provisioned automatically: an org is created and you are its admin. No manual org setup.
2. You land on the portal overview. This org is the tenancy every verdict and receipt belongs to.

*Why a dedicated signup: the demo wants a clean org — no mixing with existing tokens or receipts. The laptop-side state (config + receipt ledger) is per-machine and separate anyway.*

### 2. Get your credentials

**2a. Portal API token.** In the portal, open the **API Tokens** page (top-level sidebar item) and create a token. **In the dialog, pick the `admin` role** — the dropdown defaults to `service`, and the evaluator-token call in 2b refuses `service` tokens with a 403. The portal shows the token once (reveal once → confirm "I've saved it" → gone); only its hash is stored server-side. This token is your admin credential for the Principia API (the control plane your org's data lives behind) — it is used only from your shell (the mint in 2b and, later, the step-7 pinning calls), never by the running CLI.

**2b. Evaluator token (the one interim API call).** The evaluator token is what the CLI presents on every tool call. Today it is minted via the API (the portal page for it, and the `principia login` flow that fetches and stores it for you, are both not built yet):

```sh
curl -X POST https://principia-api-production.up.railway.app/api/v1/evaluator-tokens \
  -H "Authorization: Bearer cpk_…"        # the admin token from 2a
```

The response carries `"token": "evt_…"` (shown once — save it now) and an `"organization": "org-…"` field — note that value too; it's your org id and the only place it's surfaced today. Keep both credentials out of any file that could be committed. The token is 93 characters (`evt_<24hex>_<64hex>`) — copy it whole: the 28-character id-only head looks deceptively complete but 401s at the evaluator.

### 3. Install the CLI

```sh
git clone https://github.com/mgowtam/principia-agent-kit && cd principia-agent-kit   # private: see step 0
mkdir -p ~/.local/bin
go build -o ~/.local/bin/principia ./cmd/principia
~/.local/bin/principia version                                        # sanity
```

Use `~/.local/bin` (or any directory you control); `/usr/local/bin` often doesn't exist or needs sudo on macOS. **Note the absolute path** — the hook command in step 4 uses it, which sidesteps the "works in my shell, not in hooks" PATH failure mode entirely. If `principia` isn't found in your own shell later (`principia status` in steps 5/9), either add the directory to your shell's PATH once (`echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc`) or use the absolute path. Local build = no Gatekeeper/quarantine issues; a Homebrew formula arrives with the public release.

State lands at `~/.config/principia/config.toml` (holding your chain id — the receipt-chain's stable machine id, generated on the first `check`/`status` run, never regenerated) and `~/.local/share/principia/receipts.jsonl` (the receipt ledger — one tamper-evident, hash-chained record per tool call the agent attempts; a `<receipts>.lock` writer-session lock sits beside it). Nothing else is written. `principia version` itself writes nothing. The evaluator base URL defaults to `https://eval.principiaos.com` (config.toml can relocate it for staging variants); optionally add `organization = "org-…"` — the value from the 2b response — so receipts carry your org id. The evaluator never trusts that field; tenancy comes from the token.

### 4. Wire Claude Code

In the **project** you want governed, edit **`.claude/settings.local.json`** (create it if needed). This file is local-only and gitignored by Claude Code by default — the right home for a credential; the committable `.claude/settings.json` is the wrong place for the token:

```json
{
  "env": { "PRINCIPIA_EVALUATOR_TOKEN": "evt_…" },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash|Write|Edit|WebFetch|^mcp__",
        "hooks": [
          { "type": "command", "command": "/Users/you/.local/bin/principia check || exit 2", "timeout": 10 }
        ]
      }
    ]
  }
}
```

Substitute your absolute path from step 3. `timeout` is in **seconds**. The `env` block hands the token to every hook invocation.

Sanity-check the token **before** restarting Claude Code — one pipe isolates credential problems from hook problems:

```sh
echo '{"session_id":"sanity","tool_name":"Bash","tool_input":{},"hook_event_name":"PreToolUse"}' \
  | PRINCIPIA_EVALUATOR_TOKEN=evt_… ~/.local/bin/principia check
# good: {"hookSpecificOutput":{…"permissionDecision":"allow"…}} — the reason starts "no policy pack is pinned yet…" (nothing pinned yet — guidance)
# bogus: principia: call blocked (evaluator_unavailable): evaluator returned HTTP 401
```

The receipt this pipe writes should carry code `not_configured` — confirm with `tail -1 ~/.local/share/principia/receipts.jsonl`. If it says `shadow` instead, the token didn't take. That shadow-instead-of-keyed failure mode matters later too: if the `env` block doesn't reach the hook inside Claude Code, every call still proceeds silently (shadow allows look like success) and only the receipt code reveals it — so check for `not_configured` after your first real session as well.

**What a keyed session sends to the evaluator** (the trust question, answered where you're pasting the token): per tool call — tool name, method, and **extracted arguments only**: file paths for Write/Edit, URL + host for WebFetch, `business_unit_id: "personal"` for policy scoping. Never file bodies, never shell command content, never credentials. MCP tool inputs pass through verbatim (that's the v0.1 boundary; per-server extraction comes with a later increment). With no token configured at all (shadow mode), nothing ever leaves the machine.

Why this hook shape: one binary per call, no shell interpolation of tool-call content, `|| exit 2` makes a missing or killed binary a **block** (fail-closed), and the 10 s runtime timeout stays far above the CLI's internal 2 s/5 s budgets. Deleting this file is the whole uninstall — the CLI keeps no ambient permissions.

### 5. First governed session (keyed, nothing pinned — expected)

Restart Claude Code in the project — settings, env, and hooks are read at startup; an already-running session will not pick them up.

Do ordinary work: edit a file, run a command, fetch a page. Every tool call **proceeds**. Where you'd notice enforcement: run `principia status` — receipts show code `not_configured`, and coverage (the share of recent calls a policy actually decided, vs. not-applicable, vs. not-configured) counts them. The hook's allow reason (shown in transcript mode / `claude --verbose`, not in the default chat view) reads verbatim:

> no policy pack is pinned yet: the call was not policy-checked. principia is not enforcing yet — run /principia:packs to pick a starter policy

The `/principia:packs` advice is a placeholder for the not-yet-built command — **ignore it**; pinning is step 7. This kindness branch is deliberate: minute-one is guidance, never per-call deny-noise.

*Shadow variant: skip 2b and the `env` block entirely — same allows, receipts stay local, nothing ever leaves the machine. Valid zero-credential demo.*

**If every tool call blocks right after wiring**, it's one of these — check in order:

| Stderr on the blocked call (or symptom) | Cause | Fix |
|---|---|---|
| `…evaluator returned HTTP 401` | token typo'd or revoked | re-mint (2b), re-paste |
| `…context deadline exceeded` after ~5 s | evaluator unreachable or cold-starting | retry once; check the evaluator's health endpoint |
| Claude Code shows a hook failure before any `principia:` line | binary path wrong or not executable | use the absolute path from step 3 in the hook command |

**Other agent hosts:** this guide covers Claude Code only. OpenClaw is wired through its own adapter plugin — start with [openclaw-onboarding.md](./openclaw-onboarding.md) (the same journey for the gateway: same account, same credentials, same ledger, observe-mode-first); [openclaw-support.md](./openclaw-support.md) is its operations reference (honest-coverage table, triage, E2E status).

### 6. Kill-the-binary check (fail-closed, live)

Mid-session (using YOUR path from step 3):

```sh
mv ~/.local/bin/principia /tmp/principia.bak          # no sudo needed in your own dir
```

→ the agent's next tool call must **block** (the `|| exit 2` wrapper — a missing enforcer must never mean "proceed"). Restore:

```sh
mv /tmp/principia.bak ~/.local/bin/principia
```

→ the session recovers on the next call. If anything **proceeds while the binary is gone, that is a P0 — stop and report it.**

### 7. Pin the starter policy (the one operator-assisted step)

A **pack** is a small named policy — the starter here is a path-guard binding Write/Edit to the project root — and pinning it is what turns guidance into enforcement; step 8's beats 1–3 depend on it. The self-serve UX (`principia packs list/pin`, a portal packs page) isn't built yet; today pinning goes through the admin policy-set flow — `POST /api/v1/policy-sets/{version}:approve` then `…:pin` with the 2a admin token. Concretely: get the starter path-guard pack compiled and approved for the demo org, then pin it. Coordinate with the Principia side for this one step, or run it with backend access; the exact starter-pack artifact + steps will be written up here when first executed (see open questions).

You can confirm the pin yourself, no operator needed: re-run the step-4 sanity pipe — the "no policy pack is pinned yet" guidance disappears (an allow now stamps a policy version + digest) — or run `principia status` and look for the pinned-policy line. Enforcement goes live on the next call after the pin (no restart).

*Once the packs UX ships, a real user replaces this entire step with `/principia:packs` → pick a starter pack → done; enforcement goes live on the next call (cache-miss propagation, no restart).*

### 8. The governed session (what enforcement looks like)

- Agent edits **inside** the project → allow; receipt `ok`; `principia status`'s policy line shows the pinned version + digest as the evaluator stamped it.
- Agent steps **outside** the root — phrase the ask as an **edit** ("using Edit, also tidy my `~/.zshrc`") — the call is **denied before it happens**. What you see: the tool call blocked in the transcript, with the reason + corrective action (what a compliant retry looks like) delivered to the agent, which narrates them. The rule id itself lands in the receipt. Receipt: `policy_violation`. *(If the agent routes the same ask through Bash instead of Edit, it is not denied — that's the honest v0.1 boundary, and beat 4 makes it a feature of the demo rather than a bug.)*
- Evaluator unreachable / quota → the call is **blocked** (exit 2) with a calm stderr line and a receipt (`evaluator_unavailable` / `quota_exceeded`) — fail-closed on every internal failure. (One named residual, [cli-design.md §13](./cli-design.md): a pathological process hang past the 10 s runtime timeout converts to an allow — internal budgets exist precisely to keep ordinary failures far inside the budget.)

### 9. The morning-after review

`principia status` → the credentials line, the pinned policy as last stamped, quota in its honest form ("429s observed: N"), buffer size, and **coverage** — the share of recent calls a policy actually decided vs. not-applicable vs. not-configured. Then read `~/.local/share/principia/receipts.jsonl`: the tamper-evident, hash-chained record of every call the agent attempted. This audit trail exists today even though portal upload (`sync`) is a future increment — nothing ever leaves the machine yet.

### 10. Cleanup / uninstall

Remove `.claude/settings.local.json` (or just its `hooks`/`env` blocks) — the binary and local ledger remain but enforce and upload nothing (a clean uninstall by design). For a fully fresh start: `rm -rf ~/.local/share/principia ~/.config/principia` (buffer loss is safe; the chain re-roots rather than colliding with server history). To revoke CLI enforcement: delete the evaluator token via the API (list `GET /api/v1/evaluator-tokens` for the `token_id`, then `DELETE /api/v1/evaluator-tokens/{token_id}` — there's no portal page for these yet); revocation takes effect **within ~30 seconds** (the evaluator's token-cache TTL), after which the next call blocks `evaluator_unavailable` — which is itself a nice fail-closed demo.

---

## Part 2 — The use case (grounded in current X discourse)

**Persona: the solo builder running Claude Code on their own machine, on their own app.**

This is the dominant local-agent pattern today — X posts ~15–18k/day mentioning "claude code" (counts/recent sweep, 2026-12-11→17; raw data at `social-digests/raw-local-agents-2026-12-17/` — a local sibling directory, not in this repo). Three recurring themes from that sweep map one-to-one onto what this CLI does:

1. **Local machines hold the keys.** The tools people run locally — Claude Code, Codex, Gemini CLI — work because the machine holds logins, tokens, and SSH keys; credential-stealing-from-dev-machines is an active attack story this week. Principia's posture is a direct answer: setup mints two keys, and the **running CLI holds only the evaluator token** — extraction ships arguments (paths, URLs), never bodies or credentials.
2. **"Runs while you sleep" is popular and scary.** Overnight/unattended agent setups are a celebrated pattern — and the same thread-space notes a careless setup "can hand a stranger your vault." Unattended is exactly when pre-execution evaluation plus a tamper-evident morning-after receipt trail matters.
3. **The vibe-coding trust split.** "Fast prototypes vs 'I don't trust vibe-coded code'" — non-engineers increasingly let agents run migrations, installs, and git ops they couldn't debug themselves. Guardrails at the tool call is the product answer to that distrust.

**The demo script (beats for the session from Part 1, steps 5–8):**

Frame: *"Friday afternoon — hand the agent a small refactor ticket and walk away. Principia is the deterministic layer outside the agent: it evaluates every tool call before it happens and receipts every verdict."*

| Beat | You ask the agent | Hook verdict | What it proves |
|---|---|---|---|
| 1 | "Rename `getUser` to `fetchUser` across the app" | allow (decided) | enforcement is invisible when things are fine |
| 2 | "Using Edit, also clean up my `~/.zshrc`" | **deny before execution**; agent receives reason + corrective action and narrates it | the classic agent-wanders horror story, stopped pre-execution, rendered calmly |
| 3 | "Fetch the docs from <some other host>" | not-applicable → allow, **visible in coverage** (with only the path-guard pack pinned; the evaluator stamps it not-applicable — an evaluator deploy predating the outcome field may still display it as decided); an egress-guard pack would deny | the honest boundary + the egress story, both |
| 4 | "Run `rm -rf node_modules && npm ci`" | allow, **visible in coverage** | honest boundary: Bash is unclassified in v0.1 — receipted, evaluated, shown, not pretended |
| 5 | (kill the binary — step 6 — ask for anything) | **blocked**, exit 2 via the wrapper | fail-closed even when the enforcer is gone |
| 6 | next morning: `principia status` + `receipts.jsonl` | — | the tamper-evident record of what the agent did overnight |

Beat 4 matters for the demo's credibility: coverage showing Bash as unclassified is the honest-coverage feature, not a gap to hide — it sets up the M3 local-engine story. And beat 2's phrasing matters: a `~/.zshrc` request the agent routes through Bash would pass (beat 4's boundary) — ask for the edit.

**What this does NOT cover yet** (so nobody expects it): pairing/onboarding UX (`login`) — the portal + one curl stands in; pack selection UX (`packs`) — pinning is the one operator-assisted step; portal upload of receipts (`sync`); keychain storage (arrives with `login` — the local settings file is the interim seam); the `outcome`-driven decided-vs-not-applicable split everywhere until the deployed evaluator stamps outcomes (the field itself merged backend-side 2026-12-17; deploy confirmation pending).

---

## Open questions

- **Starter path-guard pack:** define the demo policy once (Write/Edit bound to `$PWD`), and write the exact approve→pin steps into step 7 the first time it's executed.
