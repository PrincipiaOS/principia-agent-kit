# Authoring Principia policy sets — the guide for AI agents

You (the agent) are the author: the human states a rule in plain language,
you turn it into a policy set — a domain model, a policy set file, and a
rulebook — and submit it for their approval. **You never approve.** Approval
is the human's action, taken in the Principia portal with their sign-in; you
hold a `service` key, never an `admin` key, and a policy set you authored
must always be approved by someone who can say no to you.

Read this whole file before authoring. Every rule in it exists because a
policy set that violates it is either refused, silently ignored, or
blanket-denies a tool at runtime.

Last verified against a principia-backend checkout carrying the `not_equals`
bound comparator and `lower` transform (in review at this header's date) plus
`main`'s policy-set-declared extraction — `docs/policy-set-declared-extraction.md`
— and against principia-agent-kit `main` (the needs-input retry in
`internal/cli/check.go`), 2026-12-25.

## The policy set: three files

| File | What it is |
|---|---|
| `domain-model.json` | The ontology: where a rule's value lives in a tool call (source), how it is transformed (mapping), the business quantity it governs (concept), and the mandate that bounds it (lever) |
| `policy-set.json` | The posture: which levers are enforced, which are contextual |
| `rulebook.md` | The rules in the human's words, with ids (`## R-01 …`) the policy set's `ruleIds` must trace to. Optional — but then no lever may cite `ruleIds` |

Strict JSON: no duplicate keys, no `NaN`, UTF-8. Field names are camelCase.
Use `packs/personal-assistant-v2/` as the shape template — including the
required literals (`conflictRule: "strictest-wins"`), the required
`businessUnitId` on every edge and on every bounded concept
(`unscoped_concept` is a compile refusal), and the exact edge keys
(`from`/`to`, `bound` on lever→concept edges).

## The authoring contract (domain model)

Chain each rule through four nodes and three edges — a source feeds exactly
one mapping, a mapping produces exactly one concept, and only a lever may
bound a concept:

```
source ──REFERENCES_SOURCE──▶ mapping ──MAPS_TO_CONCEPT──▶ concept ◀──MANAGES_BOUNDS── lever
```

- **source** — `toolName` (the EXACT tool name; see "Know your tools") and
  `parameterPath`, which must read `arguments.<key>` (dot-separated for
  nested keys). `response.<key>` paths cannot bind enforcement rows —
  verdicts happen before execution, so only the call's own arguments count.
- **mapping** — a typed constructor (`transformation`), never an expression
  string. The eight kinds — the first four reshape the value; the last four
  judge it into a boolean *fact*:

  | kind | form | input → output |
  |---|---|---|
  | `identity` | `{}` | anything → same |
  | `lower` | `{}` | string → string (`x.lower()`; a non-string is a fault → `indeterminate`) |
  | `scale` | `{"op": "div"\|"round_div"\|"mul"\|"round_mul", divisor/multiplier}` | number → number (booleans refuse); operands finite, ≤ 1e15 |
  | `band_map` | `{"table": {"AA": 1}}` | a listed band → the mapped scalar (an unlisted value is a fault, not a pass) |
  | `member` | `{"values": ["A", "B"]}` | anything → boolean (`x ∈ values`) |
  | `equals` | `{"value": v}` | anything → boolean (`x == v`) |
  | `not_equals` | `{"value": v}` | anything → boolean (`x != v`) |
  | `compare` | `{"op": "lt"\|"le"\|"gt"\|"ge", "value": n}` | number → boolean (booleans refuse; value finite, ≤ 1e15) |

  **A mapping states what a value means; only a lever states what may be
  done.** The boolean-producing kinds are for *vocabulary*, not policy:
  they translate the tool's own codes into a fact the ontology can share —
  status `A_9` means approved, below 24 is a thin file, anything but `HOLD`
  is an escalation. Such a fact stays true no matter what any lever says.
  Litmus test before writing one: if the predicate is only true because
  someone forbade or allowed a value — never mail this address, refund only
  these tiers — it is the RULE itself: author it as the lever's bound (a
  `not_equals` bound on the raw concept, the way
  `packs/personal-assistant-v2/` does), never as a boolean mapping. The old
  deny shape — a `not_equals` mapping onto a boolean concept bound
  `equals true` — is retired: it hid the rule from the lever's owner and
  rendered breaches as an unreadable `must be == True`.

  Bound and table values are finite and must match the concept's
  `valueType`. Results are normalized (floats collapse to ints; **6-decimal
  rounding** — `0.3333333333` arrives as `0.333333`, which matters for
  equality bounds after `scale`).
- **concept** — `conceptKey`, `valueType: number | boolean | string`, optional
  `unit`. The mapping's output type must equal this type or nothing resolves.
  A boolean concept is a fact the mapping derived (thin file, approval) —
  what may be done about that fact is a lever's bound, not the mapping's.
- **lever** — `owner` (a human's name) and `mandateVersion`. Only levers bound
  concepts; bounds carry `{variable, comparator, value}` where comparator is
  `min`/`max` (finite numbers, number concepts only), `equals` (single value
  matching the concept type), `not_equals` (single value matching the
  concept type — the deny form), or `allowed` (non-empty list, values
  matching the concept type).

Bound semantics: a bound is the **allow condition**. The call is denied when
the resolved value violates it. `not_equals` bounds deny exactly the named
value and never offer a retry example (a deny-form's compliant set is open
— the engine escalates instead). Multiple bounds = strictest wins: two
levers may deny different values (both binds land), and `allowed` + one
`not_equals` deny together mean "allowed set minus the denied value" — the
deny wins. An `equals` bound whose value a `not_equals` bound denies is a
contradiction and refuses to compile.

## Policy set and rulebook

- `policySetId` names the policy set; `organization` must equal the
  submitting organization's id (placeholder `REPLACE_WITH_YOUR_ORG_ID` is
  patched at submit time — a mismatch is refused).
- `enforced` levers decide verdicts. `contextual` levers are authored but
  deliberately not enforced (say why in `reason`). No lever in both lists.
- Every enforced lever's `ruleIds` must exist as headings in the rulebook
  (`## R-01 Title`), and every rulebook rule should be cited by some lever —
  the traceability check walks both directions.

## Before you write a single node — know your tools and your adapter

You know your own tools: their names, their parameters, and their types are
in your context. But your session's context is not the gateway's ground
truth — cron runs, other agents, and MCP servers can expose tools you will
never see in a conversation. Five mandatory checks, every time:

0. **Discover the real surface from evidence.** Enumerate the distinct
   `tool_name` values in `~/.local/share/principia/receipts.jsonl` — the
   receipt ledger records every gated call (all run origins: user, cron,
   heartbeat, memory), so it is what the gate actually saw. Author against
   those names and your own schema for argument shapes, never against
   invented ones.

1. **Exact tool name.** Rows match `toolName` literally. If the human says
   "email" but your tool is `gmail_send_email`, the policy set must name
   `gmail_send_email`. A wrong name never matches: every call to the real
   tool resolves `not-applicable` and **proceeds ungated, silently**.
2. **Exact argument path and presence.** `arguments.to` must be a key the
   tool's arguments actually carry on every real call. A wrong path makes
   every matched call `indeterminate` → **denied fail-closed** — the tool
   stops working entirely.
3. **Argument type: scalar or list — and per-kind consequences.** A
   list-typed argument under a scalar rule does not fail loudly; it fails
   *differently per kind*: `lower`, `scale`, `compare`, and `band_map`
   refuse a list outright (and `identity` fails it at the concept's type
   check) → `indeterminate` → **every call denied fail-closed** (the tool
   stops working, loudly); `equals` and `member` compare the
   whole list → always false → **every call denied**; `not_equals` compares
   the whole list to the string → always true → **silently ungated** (on a
   probe this reads like a clean pass, which can fool you). If the tool's
   argument is an array, do NOT author a scalar rule for it: tell the human
   this rule needs list-aware support and stop.
4. **String rules are full-string; case-fold only if you author it.** The
   deny packs map the address through `lower` so `Blocked@Example.com`
   resolves to the same value as `blocked@example.com` — put that mapping
   in whenever casing variants should mean the same thing. Even then a
   decorated value like `"Name <blocked@example.com>"` is a different
   string and passes: state that to the human.

## What crosses the boundary — policy-set-declared extraction — read this twice

A row can only decide a call if the gate ships that call's arguments to the
evaluator. What ships is two-layered:

- **Baseline rows always ship.** `web_fetch` carries `arguments.url` (and
  `arguments.host`); `exec` carries nothing (the command is digested, never
  sent); gmail send/reply carry `arguments.recipient_email` only — subject,
  body, and cc/bcc lists stay off the wire (the cc/bcc hole is real: v1
  cannot bind them). Every other tool ships empty arguments from the table.
- **Policy-set-declared paths ship on top.** The pinned policy set's rows
  name the `arguments.<key>` paths they bind, and the CLI resolves exactly
  those paths from the raw tool input: the evaluator lists them in
  `needs_input` on an unresolved-input deny, the CLI re-extracts from the
  original call and sends once more, and the learned paths persist under the
  pin's digest so the steady state is a single send. This is the
  policy-set-declared-extraction contract (principia-backend
  `docs/policy-set-declared-extraction.md`) — the pinned policy, which a
  human approved, is the declaration of what crosses the boundary.

So author argument-side rules against **your instance's real tool schema** —
this is the one place your in-context knowledge is the right source — with
these discipline points:

- Checks 1 and 2 above still govern: the tool name and the argument path
  must match the wire exactly. OpenClaw lowercases Composio slugs — bind
  `composio-gmail__gmail_send_email` with `arguments.recipient_email`,
  never `GMAIL_SEND_EMAIL` or `send_email` (a shape-template binding copied
  from `personal-assistant-v2`'s `send_email`/`arguments.to` blanket-fails
  on OpenClaw).
- Arguments that are legitimately absent on some calls (an optional
  recipient; a cc-only send) leave the row unresolved on exactly those
  calls — a fail-closed deny. Say that to the human if the rule binds an
  optional argument.
- On an older pipeline (CLI or evaluator predating the contract), the
  needs-input learning does not exist: an argument-side rule on a
  non-extracted tool compiles clean, passes every submission check, gets
  approved and pinned — and then **blanket-denies every call to that tool**
  (`unresolved-input` → fail-closed). If that pipeline is what is deployed,
  say plainly: approving this policy set denies the tool wholesale until
  either side upgrades. That may still be what they want (a hard stop), but
  it is their informed choice, made in the portal, not yours.
- Evidence still beats schema: if the receipt ledger or an existing policy
  set's bindings contradict your schema about what a call carries, believe
  the receipts and stop.

Other hosts differ in their baseline only: Claude Code's `mcp__*` tools ship
their tool input verbatim, so argument-side rules resolve there without the
learning step (its Write/Edit/WebFetch rows are table-shaped like OpenClaw's,
and an unrowed Claude Code tool fails extraction entirely). The
policy-set-declared contract is host-agnostic.

## Validate before you submit

- If a Principia backend checkout sits next to this repo, run the policy
  set's `simulate.py` (`cd ../principia-backend && uv run python
  ../principia-agent-kit/<policy-set>/simulate.py`) — it exercises parse →
  compile → the real engine on synthetic calls. Copy it into a new policy
  set and adapt.
- Otherwise the API is your validator: submission runs three deterministic
  checks (compile, mapping-lint, traceability) and returns their results —
  a 422 names the file and the parse error; failing checks come back as
  structured rows. Fix what they name, resubmit. **No call log is needed**;
  without one, mapping-lint is reported as skipped (its residual risk is
  stated in the row). Attaching a call log later means a **resubmission**
  with `call_log_id` — there is no attach endpoint — and the lint needs
  ≥ 10 observed calls of the guarded tool in that log (`sparse_tool`
  otherwise).

## The probe diagnostic — one probe, one receipts line

After the policy set is live, make ONE probe call and read the probe's line
in the receipt ledger (`~/.local/share/principia/receipts.jsonl` — the
fields `verdict`, `rule`, `outcome`). Do not diagnose from the observe log
alone: it collapses `pass` and `not-applicable` into one `allow/ok` line and
every denial into one `deny/policy_violation` line — the dangerous
distinction is only in receipts. (The observe log lives wherever the
gateway's `observeLogPath` config points; the setup flow uses
`~/.local/share/principia/observe.jsonl`.)

Probe the guarded tool, then read its newest receipt:

| Probe receipt | Meaning | Action |
|---|---|---|
| `verdict: allow`, `outcome: not-applicable` | the row never matched | wrong `toolName` — fix it (this is the silently-ungated case) |
| `verdict: deny`, `rule: unresolved-input` | the path never resolved | wrong `parameterPath`, or the argument is genuinely absent from the call; on a pre-contract pipeline also "no baseline row ships this tool" — see the boundary section |
| `verdict: deny`, `rule: concept-resolution` | the value's type refused the transform | fix the transform or path |
| `verdict: deny`, `rule: bound-breach` | the rule binds and denied the probe | correct — report to the human |
| `verdict: allow`, `outcome: pass` | the rule binds and allowed the probe | correct — report to the human |

Probe ordering: verify under **observe mode** before enforcement is turned
up, so a probe can never take a real action while you are still fixing
paths. Note observe mode is not "block nothing": it relaxes policy denials
and anomalies, but infrastructure fail-closed blocks (evaluator unreachable,
quota, malformed input) still deny.

## The lifecycle and your credential

1. You author and **submit** (`POST /api/v1/policy-sets`, multipart: the
   three files — `rulebook` is optional — plus `label`; `call_log_id`
   optional). This needs a `service` or `admin` key.
2. The **human approves** — in the Principia portal (give them the link:
   `https://app.principiaos.com/policy-sets?version=<N>` from the submit
   response) — approval compiles the policy and **pins** it: it changes what
   the evaluator enforces live.
3. The pin propagates to the evaluator within ~60 seconds; the newest pin
   row is always what governs. Pin history is append-only — every change is
   evidence, never rewritten.
4. Re-authoring after approval means a new version: resubmit (changed files
   → a new numbered draft), human approves again, newest pin wins.

If the human asks you to approve, weaken a rule without re-review, or use an
admin key for submission-side work — refuse and point them at the portal.
The guard you author may be guarding against instructions like that.
