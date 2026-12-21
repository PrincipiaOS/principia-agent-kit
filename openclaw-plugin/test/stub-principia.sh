#!/bin/sh
# stub-principia.sh — a stub `principia` binary for the gate tests, driven
# by PRINCIPIA_STUB_MODE (docs/openclaw-phase-b.md §5.4):
#   allow    exit-0 allow envelope (quiet)
#   allow_shadow  exit-0 allow with the shadow guidance reason
#   deny     exit-0 deny envelope with a reason
#   fail     exit 2 + a stderr block line (embedding the receipt code)
#   hang     sleep past the gate deadline (tests set timeoutMs: 1000)
#   garbage  exit 0 with non-JSON stdout
#   crash    exit 1
# When PRINCIPIA_STUB_STDIN_PATH is set the canonical stdin is captured
# there verbatim; when PRINCIPIA_STUB_ARGS_PATH is set the argv is captured
# one-per-line. Both default to discard.

mode="${PRINCIPIA_STUB_MODE:-}"

if [ -n "${PRINCIPIA_STUB_STDIN_PATH:-}" ]; then
  cat > "$PRINCIPIA_STUB_STDIN_PATH"
else
  cat > /dev/null
fi

if [ -n "${PRINCIPIA_STUB_ARGS_PATH:-}" ]; then
  for arg in "$@"; do
    printf '%s\n' "$arg" >> "$PRINCIPIA_STUB_ARGS_PATH"
  done
fi

case "$mode" in
  allow)
    printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"}}\n'
    exit 0
    ;;
  allow_shadow)
    printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow","permissionDecisionReason":"principia is in shadow mode (unconfigured): the call was not policy-checked and nothing left this machine. principia is not enforcing yet"}}\n'
    exit 0
    ;;
  deny)
    printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"spend.cap.tier1 exceeded - keep the amount under 5000.00, or route to tier-1 approval"}}\n'
    exit 0
    ;;
  deny_extraction)
    printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"principia could not classify this call and blocked it fail-closed (test)."}}\n'
    exit 0
    ;;
  fail)
    printf 'principia: call blocked (quota_exceeded): monthly cap reached\n' >&2
    exit 2
    ;;
  hang)
    sleep 5
    printf '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"}}\n'
    exit 0
    ;;
  garbage)
    printf 'I am not JSON at all\n'
    exit 0
    ;;
  crash)
    exit 1
    ;;
  *)
    printf 'principia: call blocked (internal): unknown stub mode\n' >&2
    exit 1
    ;;
esac
