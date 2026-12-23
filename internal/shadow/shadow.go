// Package shadow owns the not-configured posture (docs/cli-design.md §6.3
// step 3, §8): minute-one is guidance, not blocks — never fail-closed
// silence. Shadow mode runs with no evaluator token: the call is allowed,
// labeled, receipted locally with code "shadow", and nothing — not the
// extracted arguments, not a digest — ever leaves the machine (FR-A6).
package shadow

// GuidanceNotConfigured is the one-line next step carried in the hook
// reason and rendered by Claude Code — the launch plan's "not-configured is
// guidance" mandate. The slash command lands with the plugin increment.
const GuidanceNotConfigured = "principia is not enforcing yet — run /principia:packs to pick a starter policy"

// GuidanceShadow is the shadow-mode reason: allowed and labeled, nothing
// enforced, nothing uploaded.
const GuidanceShadow = "principia is in shadow mode (unconfigured): the call was not policy-checked and nothing left this machine. " + GuidanceNotConfigured

// GuidanceNoPolicy is the keyed-but-no-pin reason (decision D2, ledger R2):
// the evaluator's no_policy_pinned deny is rendered as a guidance ALLOW —
// the alternative is exactly the per-call deny-noise the launch plan
// forbids. Enforcement begins on the next call after a policy set is
// pinned (cache-miss propagation).
const GuidanceNoPolicy = "no policy set is pinned yet: the call was not policy-checked. " + GuidanceNotConfigured
