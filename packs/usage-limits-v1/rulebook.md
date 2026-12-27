# Personal AI Assistant Usage Rulebook

Rules the way the owner states them. The policy set cites the levers that
implement each rule (`ruleIds`); the traceability check walks that link in
both directions. R-05 and R-06 are each implemented by two levers — the
cap and the sanity bound — so both cite the same rule.

## R-01 Charge ceiling

The agent must never make a single card charge above $500, and never
makes a negative charge: amounts are at least zero, so the day's total
only grows. A breach of the ceiling offers a compliant retry (re-issue at
or below the ceiling) or routes to the owner for sign-off.

## R-02 Daily purchase ceiling

The agent must never push a day's total spend past $100. The total is the
engine's running sum of resolved charges for the UTC day; a breach denies
the charge and escalates — there is no amount the agent can retry with,
because the boundary is the day, not the charge.

## R-03 Home currency

The agent must only charge in USD. A charge naming any other currency is a
surprise (FX exposure, mis-typed code) and denies before it runs. This is
a placeholder locale — widen or change it by editing the lever's bound.

## R-04 Blocked merchant

The agent must never charge `blocked-merchant.example.com`. This is a
placeholder deny-list entry — replace it with a merchant you actually want
blocked, by editing the lever's bound.

## R-05 Email volume

The agent must never send more than 30 emails in one day, and never send
to a blank recipient. Runaway email loops are the canonical personal-agent
incident; the cap sits inside real provider envelopes (Gmail ~500/day web,
~150/day SMTP) and deliverability guidance (20–50/day for a new sender).
The 31st send denies before it runs and escalates.

## R-06 Social posting volume

The agent must never publish more than 10 posts in one day, and never
publish a blank post. The 11th post denies before it runs and escalates.

## Observe everything else (not enforced as a bound)

Every other tool call is receipted and evaluated; with only R-01..R-06
enforced, calls to tools without rows resolve `not-applicable` and
proceed. This rule is intentionally not bound to a lever — it is the
pack's posture, not a bound.
