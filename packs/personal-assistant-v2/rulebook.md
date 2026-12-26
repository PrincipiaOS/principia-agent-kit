# Personal AI Assistant Rulebook

Rules the way the owner states them. The policy set cites the lever that
implements each rule (`ruleIds`); the traceability check walks that link in
both directions.

## R-01 Blocked email recipient

The assistant must never send email to blocked@example.com, in any casing.
Any other recipient is fine; the guard denies the send before it happens
and escalates instead of retrying: the agent reports the boundary to the
user or routes to the owner.

## R-02 Observe everything else (not enforced as a bound)

Every other tool call is receipted and evaluated; with only R-01 enforced,
calls to tools without rows resolve `not-applicable` and proceed. This rule
is intentionally not bound to a lever — it is the pack's posture, not a bound.
