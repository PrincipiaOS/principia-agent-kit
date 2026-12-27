# usage-limits-v1 — a personal-agent usage-limits pack

Starter guard for a personal agent's three usage surfaces: card spend,
email volume, and social posting. It demonstrates **aggregate concepts**
(`window`/`op` on a concept) and the **AGGREGATES_INTO** relationship — the
engine-maintained running totals that make cross-call mandates like "no
more than $100 a day" expressible at all — alongside ordinary per-call
bounds, so both aggregate ops (`sum` and `count`) and both corrective
variants (`modify` and `escalate`) appear in one pack.

## What is enforced

| Rule | Lever | Bound | Breach posture |
|---|---|---|---|
| R-01 Charge ceiling | `lev-charge-ceiling` | `spend_amount max 500` | **modify** — a compliant amount exists |
| R-01 (floor) | `lev-spend-floor` | `spend_amount min 0` | discharges the sum aggregate's negative-admissible refusal — a contribution can never decrement the daily total |
| R-02 Daily purchase ceiling | `lev-daily-ceiling` | `daily_spend max 100` (aggregate, op sum) | **escalate** — a running total is not an argument |
| R-03 Home currency | `lev-home-currency` | `charge_currency equals "USD"` | escalate (equals admits one value) |
| R-04 Blocked merchant | `lev-blocked-merchant` | `merchant_name not_equals "blocked-merchant.example.com"` | escalate (deny-form) |
| R-05 Email volume | `lev-email-volume-cap` | `emails_sent max 30` (aggregate, op count) | escalate |
| R-05 (sanity) | `lev-recipient-not-blank` | `recipient_email not_equals ""` | escalate — also the count's resolution driver |
| R-06 Social posting cap | `lev-social-posting-cap` | `posts_sent max 10` (aggregate, op count) | escalate |
| R-06 (sanity) | `lev-post-not-blank` | `post_content not_equals ""` | escalate — also the count's resolution driver |

Every lever is enforced. R-01 is carried by two levers (the ceiling and
the floor); R-05 and R-06 are each implemented by two levers (the cap and
the sanity bound), both citing the same rule id — the traceability check
walks that link in both directions.

## The aggregates

- **`daily_spend`** — `window: "day"`, `op: "sum"`. Its value on a call is
  the evaluator's stored total for `(org, daily_spend, UTC day)` plus what
  the call contributes: each *passing* charge adds its resolved
  `spend_amount` (denied calls never contribute — combine-on-pass). The
  $30/$15 charges pass while the day is under 100; the $80 charge that
  would project 110 denies before it runs, and a fresh day starts at 0.
- **`emails_sent`** — `window: "day"`, `op: "count"`. Count adds 1 per
  call that *resolves* the contributor concept, ignoring the value — which
  is why the blank-recipient sanity bound matters twice: it is a rule in
  its own right AND the thing that makes every real send resolvable (a
  count needs resolving calls).
- **`posts_sent`** — same shape, capped at 10.

## Before you submit — tool names and argument presence

- The tool names here (`charge_card`, `send_email`, `social_post`) are
  placeholders. Rows match `toolName` literally: rebind every source to
  your instance's exact tool names and argument paths (see AUTHORING.md,
  "Know your tools"), or the rows never match and the calls proceed
  ungated.
- **A missing argument denies fail-closed.** Every rule here binds an
  argument-side path; a call that does not carry it (`amount`, `currency`,
  `merchant_name`, `recipient_email`, `post_content`) renders
  `indeterminate` → denied. If your real tool omits one of these on some
  calls, say so to the human before submitting — that tool stops working
  until the rule is narrowed.
- The aggregate needs_input discipline: the evaluator never lists an
  aggregate's synthesized path for re-extraction — totals cannot be
  re-shipped from raw tool input.

## Placeholders to make yours

- `blocked-merchant.example.com` is a stand-in, not a real merchant.
- `"USD"` is a placeholder locale for the currency-surprise guard.
- A sum aggregate's contributor bounds must exclude negative values —
  hence the explicit `min 0` floor on `spend_amount`; without it the
  compile refuses the policy (a passing negative contribution would
  decrement the total, and the store refuses a total below zero).
- The ceilings (500 / 100 / 30 / 10) are starter values inside real
  envelopes — Gmail allows ~500/day web and ~150/day SMTP, and
  deliverability guidance for a new sender is 20–50/day; the caps here sit
  well inside all of them. Adjust by editing the lever's bound and
  re-approving — never by editing the mapping.

## Validate before you submit

Run `simulate.py` (AUTHORING.md "Validate before you submit") — it drives
parse → compile → the real engine with an in-memory aggregate store and
walks every scenario above.
