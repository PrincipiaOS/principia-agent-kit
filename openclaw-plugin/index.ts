// principia-gate — OpenClaw adapter for the principia CLI (phase B).
//
// This file is the ONLY SDK-touching module (bun test cannot resolve
// `openclaw/plugin-sdk/*` outside the Gateway process): it reads nothing,
// decides nothing, and delegates to gate.ts. All logic — config resolution,
// the misconfiguration guards, the subprocess, the §5.1 mapping — lives in
// gate.ts and is unit-tested there (openclaw-plugin/test/gate.test.ts).
//
// before_tool_call needs no conversation-access grant and is dispatched for
// every run origin (user, cron, heartbeat, memory flushes) with no opt-in:
// scheduled agents are gated by default. Omitting `matcher` gates all
// tools, which is the point — unknown tools evaluate as unclassified on the
// Go side and are never denied for lack of a table row.
import { definePluginEntry } from "openclaw/plugin-sdk/plugin-entry";
import { registerGate } from "./gate.ts";

export default definePluginEntry({
  id: "principia-gate",
  name: "Principia Gate",
  description:
    "Evaluates every OpenClaw tool call against the pinned Principia policy via the local principia CLI; appends a tamper-evident receipt. Fail-closed.",
  register(api) {
    registerGate(api);
  },
});
