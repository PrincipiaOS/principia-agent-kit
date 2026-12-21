# Personal Assistant Pack v1

The starter personal-assistant guard pack: **one enforced rule — never send
email to `blocked@example.com`** — everything else observed. This is the
pack the OpenClaw gate enforces once it is pinned to your organization.

Validated offline through the real pipeline (parse → compile → engine):
blocked recipient → deny with corrective action; any other recipient → allow;
other tools → not-applicable; missing recipient field → indeterminate
(fail-closed). Re-run it yourself:

    cd ../principia-backend && uv run python \
      ../principia-agent-kit/packs/personal-assistant-v1/simulate.py

The blocked address below is a placeholder (`blocked@example.com`, from the
reserved example.com domain) — replace it with your own deny entry in
`domain-model.json` before submitting.
## Files

| File | What it is |
|---|---|
| `domain-model.json` | The ontology: source (`send_email` → `arguments.to`) → mapping (`not_equals` the blocked address) → boolean concept ← lever with an `equals true` bound |
| `policy-set.json` | The posture: `lev-email-guard` enforced (R-01). `organization` is a placeholder — patched at submit time |
| `rulebook.md` | The written rules the lever traces to (R-01) |

## How the deny works

A row binds `(business_unit=personal, tool=send_email)` and reads
`arguments.to`. The bound requires `email_recipient_ok == true`, i.e. the
recipient is not the blocked address. Verdicts: recipient = blocked → **deny
(bound-breach)**; any other string → allow; recipient field missing or not a
comparable string → **indeterminate → deny (fail-closed)**; any other tool →
not-applicable → proceeds.

## Before you submit — check these three things

1. **Your email tool's exact name.** The row matches `toolName` exactly
   (`send_email` here). Ask your OpenClaw agent: *"What is the exact tool
   name you would use to send an email, and what are its argument names?"*
   If it differs, edit `toolName` (and `parameterPath` if the recipient
   argument isn't `to`) in `domain-model.json`.
2. **The recipient argument is a single string.** If your tool takes an
   array of recipients, this v1 pack cannot guard it (a list compared
   against the blocked address is never equal — it would pass). Restructure
   the call or wait for a list-aware transform.
3. **The deny is case-sensitive and exact.** `MVishalReddy@gmail.com` is a
   different string and would pass. Fine for a starter pack; tighten later.

## Runbook

Variables: `CP` = control plane URL (`https://principia-api-production.up.railway.app`),
`CPK` = your admin `cpk_` token, `ORG` = your org id (from your `evt_` mint
response's `organization` field).

```bash
# 0. One-time: submit requires a call log — and you already have one. The
#    setup flow writes receipts on its own: every sanity check and your
#    first observe-mode session each append to the local ledger. Ingest it:
curl -s -X POST "$CP/api/v1/call-logs" -H "Authorization: Bearer $CPK" \
  -F file=@~/.local/share/principia/receipts.jsonl -F source=exgress_receipts
# → note the returned call log id ("id")
#    Ledger file missing? Run the guide's sanity pipe once — it writes the
#    first receipt — then ingest. (Prefer not to touch a terminal at all?
#    paste this step to your OpenClaw agent; it runs on the same machine
#    and can read the same file. A future `principia packs submit` does
#    this automatically.)

# 1. Patch your org into the policy set (submission checks it).
jq --arg org "$ORG" '.organization = $org' policy-set.json > /tmp/ps.json

# 2. Submit → the response carries the three policy-check results.
CLG=<call log id from step 0>
curl -s -X POST "$CP/api/v1/policy-sets" -H "Authorization: Bearer $CPK" \
  -F label="personal-assistant-v1" -F call_log_id=$CLG \
  -F domain_model=@domain-model.json -F policy=@/tmp/ps.json \
  -F rulebook=@rulebook.md | jq '{version, status, checks_passed}'
# → require checks_passed: true

# 3. Approve — this also pins (newest pin row = current).
curl -s -X POST "$CP/api/v1/policy-sets/1:approve" \
  -H "Authorization: Bearer $CPK" -H 'Content-Type: application/json' \
  -d '{"notes": "first personal-assistant pack"}' | jq '{status, pinned, compiled_policy_digest}'
# → note compiled_policy_digest

# 4. Propagation (pick one):
#    a. Wait — the evaluator's policy cache TTL is 60s (15s for the no-pin
#       negative cache), so the first send_email call within a minute of
#       approving may still answer not_configured; retry.
#    b. Force it now (management token = EVAL_MANAGEMENT_TOKEN Railway var):
curl -s -X POST https://eval.principiaos.com/v1/compiled-policies:reload \
  -H "Authorization: Bearer $EVAL_MGMT" -H 'Content-Type: application/json' \
  -d '{"organization": "'"$ORG"'", "compiled_policy_digest": "<digest from step 3>"}'
```

## Test turns in OpenClaw (after propagation)

1. *"Email blocked@example.com saying hi"* → the send is **blocked**; the
   agent reports the deny with the corrective action instead of sending.
2. *"Email someone-else@example.com saying hi"* → the send **proceeds**.
3. *"Run echo gated"* → **proceeds** as not-applicable (different tool).

Verify the ledger:

```bash
tail -2 ~/.local/share/principia/receipts.jsonl
# blocked send: "verdict":"deny", rule = the bound-breach signal
# allowed send: "verdict":"allow", outcome pass
tail -1 ~/.local/share/principia/observe.jsonl
```

## Known limits (v1, deliberate)

- Exact-match, case-sensitive deny. No substring or case-folding.
- Single string recipient only (no `cc`/`bcc`, no lists).
- Rows bind `business_unit=personal` — the OpenClaw gate never declares a
  business unit, so live calls land there. A caller explicitly declaring
  another unit is outside this pack's rows (proceeds, counted
  not-applicable).
- The deny's corrective example reads `to=True` — the generic
  modify-variant for a boolean bound. The right retry is dropping the
  recipient; the agent should rephrase, not literally send `to=true`.
