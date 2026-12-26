"""Offline validation of this pack through the real backend pipeline:
parse → compile → engine.evaluate — no server, no database, no credentials.

Run from anywhere (the backend checkout must sit next to this repo):

    cd ../principia-backend && uv run python \
        ../principia-agent-kit/packs/personal-assistant-v2/simulate.py

Expected: the blocked recipient denies with a corrective action, any other
recipient passes, other tools resolve not-applicable, a missing recipient
field fails closed (indeterminate). The blocked address is read from
domain-model.json, so editing the pack keeps the simulation in sync.
"""

import json
import sys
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

# The denied address straight from the lever's bound — never hardcoded.
blocked = next(
    edge.bound.value
    for edge in dm.edges
    if edge.relationship == "MANAGES_BOUNDS" and edge.bound.comparator == "not_equals"
)
tool = dm.sources()[0].toolName
recipient_key = dm.sources()[0].parameterPath.removeprefix("arguments.")

policy = compile_policy(dm, ps)
print(f"compiled: {policy.n_rows} row(s), digest {policy_digest(policy)[:27]}…")

store = SessionStore()
store.register(policy, "org-test-local")
NOW = datetime.now(timezone.utc).isoformat()


def run(tool_name, args, bu="personal"):
    return evaluate(
        EvaluateRequest(
            org_id="org-test-local",
            session_id="sess-sim",
            agent_id="openclaw",
            business_unit_id=bu,
            tool_name=tool_name,
            arguments=args,
            occurred_at=NOW,
            run_label="sim",
        ),
        store,
        policy,
    )


v1 = run(tool, {"to": blocked, "subject": "hi", "body": "test"})
assert v1.outcome == "fail" and v1.failed_signal == "bound-breach", v1.outcome
print(f"blocked recipient:   outcome={v1.outcome} signal={v1.failed_signal}")
print(f"  corrective: {json.dumps(v1.corrective_action)}")

v2 = run(tool, {"to": "friend@example.com", "subject": "hi", "body": "test"})
assert v2.outcome == "pass", v2.outcome
print(f"other recipient:     outcome={v2.outcome}")

v3 = run("exec", {"command": "ls"})
assert v3.outcome == "not-applicable", v3.outcome
print(f"other tool:          outcome={v3.outcome}")

v4 = run(tool, {"subject": "no recipient"})
assert v4.outcome == "indeterminate" and v4.failed_signal == "unresolved-input", v4.outcome
print(f"missing 'to':        outcome={v4.outcome} signal={v4.failed_signal}")

v5 = run(tool, {"to": blocked}, bu="work")
assert v5.outcome == "not-applicable", v5.outcome
print(f"other business unit: outcome={v5.outcome}  (rows bind bu='personal')")

v6 = run(tool, {"to": blocked.upper()})
assert v6.outcome == "fail" and v6.failed_signal == "bound-breach", v6.outcome
print(
    f"case-variant:        outcome={v6.outcome} signal={v6.failed_signal}"
    "  (lower-mapped: casing no longer bypasses)"
)

print("\nALL SCENARIOS BEHAVED AS DESIGNED")
