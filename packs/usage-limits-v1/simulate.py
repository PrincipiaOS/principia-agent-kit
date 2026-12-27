"""Offline validation of this pack through the real backend pipeline:
parse → compile → engine.evaluate — no server, no database, no credentials.

Run from anywhere (the backend checkout must sit next to this repo):

    cd ../principia-backend && uv run python \
        ../principia-agent-kit/packs/usage-limits-v1/simulate.py

Expected: the daily-spend aggregate denies the charge that crosses the day's
total (a pass, then a charge that projects past the daily ceiling), denied
calls never contribute, a count aggregate stops the cap-plus-one-th email
and post, the sanity bounds deny blank recipients/bodies, the currency and
merchant guards deny surprises, the per-charge cap offers a modify retry,
and a fresh day reads zero. Thresholds and the deny value are read from
the pack files, so editing them keeps the simulation in sync (the printed
prose does carry the scenario numbers, and the modify scenario assumes the
per-charge ceiling exceeds what earlier scenarios have spent).

The in-memory aggregate store mirrors what the evaluator service runs:
the engine projects `stored + contributions this call` through an injected
reader, and a passing call commits its contribution after the verdict —
exactly the handler's combine-on-pass rule, in miniature.
"""

import json
import sys
from collections import defaultdict
from datetime import datetime, timezone
from pathlib import Path

BACKEND = Path(__file__).resolve().parents[3] / "principia-backend"
if not BACKEND.exists():
    sys.exit(f"backend checkout not found at {BACKEND} — adjust BACKEND")
sys.path.insert(0, str(BACKEND))

from app.enforcement.authoring import parse_domain_model, parse_policy_set
from app.enforcement.compiler import compile_policy
from app.enforcement.engine import EvaluateRequest, evaluate
from app.enforcement.policy import policy_digest
from app.enforcement.session import SessionStore

PACK = Path(__file__).resolve().parent

dm = parse_domain_model((PACK / "domain-model.json").read_text())
ps_raw = json.loads((PACK / "policy-set.json").read_text())
ps_raw["organization"] = "org-test-local"  # the runbook's jq step, simulated
ps = parse_policy_set(json.dumps(ps_raw))

# Bounds straight from the levers — never hardcoded.
bounds = {
    (edge.to_node, edge.bound.variable): edge.bound.value
    for edge in dm.edges
    if edge.relationship == "MANAGES_BOUNDS"
}
DAILY_CEILING = bounds[("con-daily-spend", "daily_purchase_ceiling")]
EMAIL_CAP = bounds[("con-emails-sent", "email_volume_cap")]
POST_CAP = bounds[("con-posts-sent", "social_posting_cap")]
HOME_CURRENCY = bounds[("con-charge-currency", "home_currency")]
BLOCKED_MERCHANT = bounds[("con-merchant-name", "blocked_merchant")]

policy = compile_policy(dm, ps)
print(f"compiled: {policy.n_rows} row(s), digest {policy_digest(policy)[:27]}…")
aggregate_rows = [
    row
    for rows in policy.rows_by_tool.values()
    for row in rows
    if row.aggregate_key is not None
]
assert {row.aggregate_key for row in aggregate_rows} == {"daily_spend", "emails_sent", "posts_sent"}

# The contributor → aggregate and aggregate-key → op maps, read off the
# compiled rows exactly as the evaluator's handler reads them.
TARGETS: dict[str, tuple[str, ...]] = {}
OPS: dict[str, str] = {}
for rows in policy.rows_by_tool.values():
    for row in rows:
        if row.aggregates_into:
            TARGETS[row.concept_id] = row.aggregates_into
        if row.aggregate_key is not None and row.aggregate_op is not None:
            OPS[row.aggregate_key] = row.aggregate_op


class MemoryAggregates:
    """One process's view of one day's totals (the real store warms one day
    bucket at a time; the day comes from each call's declared occurred_at)."""

    def __init__(self) -> None:
        self.values: dict[tuple[str, str], float] = {}

    def get(self, org_id: str, key: str) -> float:
        return self.values.get((org_id, key), 0.0)

    def commit_from(self, resolved_inputs: list[dict]) -> None:
        """Combine-on-pass: dedupe per contributor concept, the op decides
        the delta. Denied calls never reach here."""
        seen: dict[str, object] = {}
        for entry in resolved_inputs:
            concept_id = entry["conceptKey"]
            if concept_id in TARGETS and concept_id not in seen:
                seen[concept_id] = entry["value"]
        for concept_id, value in seen.items():
            for key in TARGETS[concept_id]:
                delta = 1 if OPS.get(key) == "count" else float(value)  # type: ignore[arg-type]
                self.values[(ORG, key)] = self.values.get((ORG, key), 0.0) + delta


ORG = "org-test-local"
BU = "personal"
DAY1 = "2027-01-05T10:00:00Z"
DAY2 = "2027-01-06T10:00:00Z"

stores: dict[str, MemoryAggregates] = defaultdict(MemoryAggregates)
store = SessionStore()
store.register(policy, ORG)


def run(tool_name: str, args: dict, occurred_at: str = DAY1) -> object:
    """One evaluated call against the day's warmed store, then the
    combine-on-pass commit if it passed."""
    aggregates = stores[occurred_at[:10]]
    verdict = evaluate(
        EvaluateRequest(
            org_id=ORG,
            session_id="sess-sim",
            agent_id="openclaw",
            business_unit_id=BU,
            tool_name=tool_name,
            arguments=args,
            occurred_at=occurred_at,
            run_label="sim",
        ),
        store,
        policy,
        counter_reader=aggregates.get,
    )
    if verdict.outcome == "pass":  # type: ignore[attr-defined]
        aggregates.commit_from(verdict.resolved_inputs)  # type: ignore[attr-defined]
    return verdict


def total(key: str, occurred_at: str = DAY1) -> float:
    return stores[occurred_at[:10]].values.get((ORG, key), 0.0)


# -- the daily-spend sum -----------------------------------------------------

v = run("charge_card", {"amount": 30, "currency": "USD", "merchant_name": "coffee.example.com"})
assert v.outcome == "pass" and total("daily_spend") == 30, (v.outcome, total("daily_spend"))  # type: ignore[attr-defined]
print(f"$30 charge:          outcome=pass  daily_spend={total('daily_spend'):.0f}")

v = run("charge_card", {"amount": 80, "currency": "USD", "merchant_name": "books.example.com"})
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
assert v.corrective_action["variant"] == "escalate", v.corrective_action["variant"]  # type: ignore[index]
assert "110" in v.corrective_action["escalation"]["instruction"]  # type: ignore[index]
assert total("daily_spend") == 30, "a denied call must never contribute"
print(f"$80 charge:          outcome=fail  projected 30+80=110 > {DAILY_CEILING:.0f}  "
      f"escalates (no retry value); total still {total('daily_spend'):.0f}")

v = run("charge_card", {"amount": 15, "currency": "USD", "merchant_name": "coffee.example.com"})
assert v.outcome == "pass" and total("daily_spend") == 45, (v.outcome, total("daily_spend"))  # type: ignore[attr-defined]
print(f"$15 charge:          outcome=pass  daily_spend={total('daily_spend'):.0f}")

v = run("charge_card", {"amount": 600, "currency": "USD", "merchant_name": "desk.example.com"})
assert v.outcome == "fail" and v.corrective_action["variant"] == "modify", v.corrective_action  # type: ignore[attr-defined, index]
per_charge_ceiling = int(bounds[("con-spend-amount", "charge_ceiling")])
assert f"amount={per_charge_ceiling}" in v.corrective_action["compliantExample"]  # type: ignore[index]
assert total("daily_spend") == 45
print("                     per-charge breach: first breach wins → modify "
      f"({v.corrective_action['compliantExample']})")  # type: ignore[index]

v = run("charge_card", {"amount": 10, "currency": "EUR", "merchant_name": "coffee.example.com"})
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
assert v.corrective_action["boundary"]["variable"] == "home_currency"  # type: ignore[index]
print(f"EUR charge:          outcome=fail  {HOME_CURRENCY!r} is the only home currency")

v = run(
    "charge_card",
    {"amount": 10, "currency": "USD", "merchant_name": BLOCKED_MERCHANT},
)
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
print(f"blocked merchant:    outcome=fail  deny-list denies before the charge runs")

# -- the email count ---------------------------------------------------------

for i in range(int(EMAIL_CAP)):
    v = run("send_email", {"recipient_email": f"user-{i}@example.com"})
    assert v.outcome == "pass", (i, v.outcome)  # type: ignore[attr-defined]
assert total("emails_sent") == EMAIL_CAP
print(f"email volume:        {EMAIL_CAP:.0f} sends pass, count commits +1 per resolving call")

v = run("send_email", {"recipient_email": "one-too-many@example.com"})
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
assert total("emails_sent") == EMAIL_CAP
print(f"                     send {EMAIL_CAP:.0f}+1: {EMAIL_CAP:.0f}+1 > {EMAIL_CAP:.0f} — denies before it runs")

v = run("send_email", {"recipient_email": ""})
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
print("                     blank recipient: the sanity bound denies; count unaffected")

# -- the post count ----------------------------------------------------------

for i in range(int(POST_CAP)):
    v = run("social_post", {"post_content": f"post number {i}"})
    assert v.outcome == "pass", (i, v.outcome)  # type: ignore[attr-defined]
assert total("posts_sent") == POST_CAP

v = run("social_post", {"post_content": "one post too many"})
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
print(f"post volume:         the 11th post denies ({POST_CAP:.0f}+1 > {POST_CAP:.0f})")

v = run("social_post", {"post_content": ""})
assert v.outcome == "fail" and v.failed_signal == "bound-breach", v.outcome  # type: ignore[attr-defined]
print("                     blank body: sanity bound denies")

# -- a fresh day -------------------------------------------------------------

v = run("charge_card", {"amount": 80, "currency": "USD", "merchant_name": "books.example.com"}, occurred_at=DAY2)
assert v.outcome == "pass", v.outcome  # type: ignore[attr-defined]
assert total("daily_spend", DAY2) == 80 and total("daily_spend", DAY1) == 45
print(f"fresh day:           yesterday's 45 is not today's — {DAY2[:10]} starts at 0, "
      f"$80 passes (80 ≤ {DAILY_CEILING:.0f})")

v = run("exec", {"command": "ls"})
assert v.outcome == "not-applicable", v.outcome  # type: ignore[attr-defined]
print(f"unguarded tool:      outcome={v.outcome}  (rows bind bu={BU} tools only)")  # type: ignore[attr-defined]

print("\nALL SCENARIOS BEHAVED AS DESIGNED")
