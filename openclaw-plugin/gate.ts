// gate.ts — the principia-gate logic, PURE: no OpenClaw imports (bun test
// cannot resolve `openclaw/plugin-sdk/*` outside the Gateway process —
// docs/openclaw-phase-b.md §5). Everything testable lives here; index.ts is
// the only SDK-touching file and delegates to registerGate().
//
// Contract (docs/openclaw-phase-b.md §5.1, normative):
//   exit 0 allow envelope            → undefined (call proceeds)
//   exit 0 deny envelope             → block, permissionDecisionReason verbatim
//   exit 2                           → block, the check stderr line verbatim
//   anomaly (spawn fail / timeout after kill / exit∉{0,2} / unparseable
//   stdout)                          → block, evaluator_unavailable wording
// `params` is never returned (a rewrite would trigger the host's
// trusted-policy re-evaluation) and `requireApproval` is never returned in
// v1. Fail-closed completeness: the ONLY paths that return undefined are
// the exit-0 allow and the observe-mode relaxation of a deny/anomaly.

import { spawn } from "node:child_process";
import { appendFileSync } from "node:fs";

// The one anomaly wording, verbatim from the phase-B spec.
export const EVALUATOR_UNAVAILABLE_BLOCK =
  "principia: call blocked (evaluator_unavailable): decision unavailable";
const CANCELLED_BLOCK = "principia: call cancelled";

export interface GateEvent {
  toolName?: string;
  params?: Record<string, unknown>;
}

export interface GateContext {
  sessionId?: string;
  trigger?: string;
  abortSignal?: AbortSignal;
}

export interface GateLogger {
  info(message: string): void;
  error(message: string): void;
}

export interface GateResult {
  block: true;
  blockReason: string;
}

export interface GateApi {
  on(
    name: "before_tool_call",
    handler: (event: GateEvent, ctx: GateContext) => GateResult | undefined | Promise<GateResult | undefined>,
  ): void;
  pluginConfig?: unknown;
  logger: GateLogger;
}

export interface GateConfig {
  binaryPath: string;
  workspaceDir: string;
  timeoutMs: number;
  observeMode: boolean;
  observeLogPath?: string;
  // Non-empty ⇒ misconfigured: every call blocks with the guard wording.
  missingKeys: string[];
}

const DEFAULT_TIMEOUT_MS = 6000;
const SCHEMA_MIN_TIMEOUT_MS = 1000;
const SCHEMA_MAX_TIMEOUT_MS = 10000;

// resolveConfig applies the code-side defaults (the host does NOT apply
// JSON-Schema `default`s) and clamps timeoutMs to the schema's own bounds —
// belt and braces against a host that validates the schema only partially.
export function resolveConfig(raw: unknown): GateConfig {
  const cfg = (raw ?? {}) as Record<string, unknown>;
  const str = (key: string): string =>
    typeof cfg[key] === "string" ? (cfg[key] as string).trim() : "";

  const missingKeys: string[] = [];
  const binaryPath = str("binaryPath");
  const workspaceDir = str("workspaceDir");
  if (!binaryPath) missingKeys.push("binaryPath");
  if (!workspaceDir) missingKeys.push("workspaceDir");

  let timeoutMs = DEFAULT_TIMEOUT_MS;
  if (typeof cfg.timeoutMs === "number" && Number.isFinite(cfg.timeoutMs)) {
    timeoutMs = Math.min(
      SCHEMA_MAX_TIMEOUT_MS,
      Math.max(SCHEMA_MIN_TIMEOUT_MS, Math.trunc(cfg.timeoutMs)),
    );
  }

  const observeLogPath = str("observeLogPath");
  return {
    binaryPath,
    workspaceDir,
    timeoutMs,
    observeMode: cfg.observeMode === true,
    observeLogPath: observeLogPath || undefined,
    missingKeys,
  };
}

// registerGate is what index.ts's definePluginEntry.register calls. It
// reads pluginConfig, applies the §5.2 misconfiguration guards (log an
// error naming the keys; the gate blocks every call), and registers the
// one hook.
export function registerGate(api: GateApi): void {
  const cfg = resolveConfig(api.pluginConfig);
  if (cfg.missingKeys.length > 0) {
    api.logger.error(
      `principia-gate: misconfigured: missing required config key(s): ${cfg.missingKeys.join(", ")} — every tool call will be blocked until plugins.entries.principia-gate.config carries them`,
    );
  }
  api.on("before_tool_call", (event, ctx) => runGate(cfg, event, ctx, api.logger));
}

interface Outcome {
  decision: "allow" | "deny" | "block";
  // The receipt code where the gate can know it (exit-2 lines embed it;
  // the exit-0 renders have stable prefixes from internal/evaluate +
  // internal/shadow), or the anomaly name.
  code: string;
  reason?: string;
  // Whether observe mode may relax this outcome to undefined (the call
  // proceeds). Decided at the SOURCE ROW, never inferred from the code
  // string: §5.1 relaxes exactly the deny row and the anomaly row (spawn
  // failure / timeout-after-kill / unparseable stdout / non-{0,2} exits).
  // Exit-2 fail-closed rows (quota, unreachable evaluator, malformed
  // input, internal fault), cancelled, and misconfigured are NOT in the
  // anomaly set — observe mode records them and still blocks, because
  // they are enforcement/broken-installation states, not policy verdicts
  // to trial.
  relaxable: boolean;
}

export function runGate(
  cfg: GateConfig,
  event: GateEvent,
  ctx: GateContext,
  logger: GateLogger,
): Promise<GateResult | undefined> {
  if (cfg.missingKeys.length > 0) {
    // §5.2 guard: block EVERY call, naming a required key. Never relaxed
    // by observe mode — a misconfigured gate is not an enforcement
    // decision to observe, it is a broken installation.
    return Promise.resolve(
      settle(cfg, event, ctx, logger, {
        decision: "block",
        code: "misconfigured",
        reason: `principia: misconfigured: ${cfg.missingKeys[0]} is required`,
        relaxable: false,
      }),
    );
  }
  if (ctx.abortSignal?.aborted) {
    // A cancelled call must not proceed un-evaluated (§5.1 step 4 —
    // unconditional; observe mode does not relax it).
    return Promise.resolve(
      settle(cfg, event, ctx, logger, {
        decision: "block",
        code: "cancelled",
        reason: CANCELLED_BLOCK,
        relaxable: false,
      }),
    );
  }
  return runCheck(cfg, event, ctx).then((outcome) =>
    settle(cfg, event, ctx, logger, outcome),
  );
}

// runCheck spawns `<binaryPath> check --agent openclaw [--trigger <value>]`
// with the canonical Claude-Code-shaped stdin and maps the result per the
// §5.1 table. The trigger is forwarded verbatim and unvalidated — the Go
// side tolerates-and-strips unknown values into claim-omission, so a future
// host value degrades gracefully.
function runCheck(cfg: GateConfig, event: GateEvent, ctx: GateContext): Promise<Outcome> {
  return new Promise<Outcome>((resolve) => {
    const argv = ["check", "--agent", "openclaw"];
    if (ctx.trigger) {
      argv.push("--trigger", ctx.trigger);
    }

    let stdout = "";
    let stderr = "";
    let settled = false;
    let timedOut = false;
    let child: ReturnType<typeof spawn>;

    const anomaly = anomalyOutcome;

    const finish = (outcome: Outcome): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      ctx.abortSignal?.removeEventListener("abort", onAbort);
      resolve(outcome);
    };

    // killTree signals the whole process group, not just the direct
    // child: an orphaned grandchild holding the stdio pipes would
    // otherwise keep the close event pending past the deadline (the hang
    // test pins exactly this). detached:true gives the child its own
    // group; process.kill(-pid) is the group signal, child.kill() is the
    // fallback where group signals fail (e.g. Windows).
    const killTree = (): void => {
      try {
        if (child.pid != null) process.kill(-child.pid, "SIGKILL");
      } catch {
        try {
          child.kill("SIGKILL");
        } catch {
          // already gone; close settles
        }
      }
    };

    // Deadline: kill on expiry; the close handler then maps the kill as
    // the anomaly (never an allow — a timed-out decision is no decision).
    const timer = setTimeout(() => {
      timedOut = true;
      killTree();
    }, cfg.timeoutMs);

    const onAbort = (): void => {
      // Host cancelled mid-flight: kill the subprocess and block as
      // cancelled — same unconditional rule as the entry check.
      timedOut = false;
      killTree();
      finish({ decision: "block", code: "cancelled", reason: CANCELLED_BLOCK, relaxable: false });
    };
    ctx.abortSignal?.addEventListener("abort", onAbort, { once: true });

    try {
      // Environment inherited: the evt_ token arrives via the Gateway's
      // own env (docs/openclaw-support.md step 2) — it never passes
      // through plugin config, argv, or logs.
      child = spawn(cfg.binaryPath, argv, {
        stdio: ["pipe", "pipe", "pipe"],
        detached: true,
      });
    } catch {
      clearTimeout(timer);
      ctx.abortSignal?.removeEventListener("abort", onAbort);
      resolve(anomaly());
      return;
    }

    child.on("error", () => finish(anomaly())); // spawn failure (ENOENT, ...)
    child.stdout?.on("data", (chunk: Buffer) => {
      stdout += chunk.toString("utf8");
    });
    child.stderr?.on("data", (chunk: Buffer) => {
      stderr += chunk.toString("utf8");
    });
    // The child can exit before/while the stdin write lands (fail stub);
    // EPIPE here is expected and the close handler still settles.
    child.stdin?.on("error", () => {});
    child.stdin?.end(canonicalStdin(cfg, event, ctx));

    child.on("close", (code) => {
      if (timedOut) return finish(anomaly());
      if (code === 0) return finish(mapEnvelope(stdout));
      if (code === 2) {
        // check's stderr is the calm one-liner — "principia: call blocked
        // (<code>): <detail>" — pass it through verbatim (trimmed). The
        // exit-2 row is fail-closed enforcement, NOT part of §5.1's
        // anomaly set: observe mode records it and still blocks.
        const line = stderr.trim();
        return finish({
          decision: "block",
          code: parseBlockCode(line),
          reason: line || "principia: call blocked",
          relaxable: false,
        });
      }
      finish(anomaly()); // exit 1, signals, anything else
    });
  });
}

// canonicalStdin is the exact Claude Code PreToolUse shape the check
// adapter parses (hookspec.HookInput): params pass through VERBATIM —
// the local stdin is the designed IPC; the privacy boundary is the Go
// side's extraction (digests, never raw payloads, leave the machine).
function canonicalStdin(cfg: GateConfig, event: GateEvent, ctx: GateContext): string {
  return (
    JSON.stringify({
      session_id: ctx.sessionId,
      tool_name: event.toolName,
      tool_input: event.params ?? {},
      cwd: cfg.workspaceDir,
      hook_event_name: "PreToolUse",
    }) + "\n"
  );
}

// mapEnvelope parses the exit-0 decision envelope. Anything that does not
// parse as { hookSpecificOutput: { permissionDecision: "allow" | "deny" }}
// is an anomaly (fail-closed), per §5.1 step 3.
function mapEnvelope(stdout: string): Outcome {
  let parsed: {
    hookSpecificOutput?: {
      permissionDecision?: string;
      permissionDecisionReason?: string;
    };
  };
  try {
    parsed = JSON.parse(stdout);
  } catch {
    return anomalyOutcome();
  }
  const inner = parsed?.hookSpecificOutput;
  const decision = inner?.permissionDecision;
  const reason = inner?.permissionDecisionReason ?? "";
  if (decision === "allow") {
    return { decision: "allow", code: allowCode(reason), relaxable: false };
  }
  if (decision === "deny") {
    if (!reason.trim()) {
      // A deny without a reason is a malformed envelope: the anomaly
      // wording (still a block) beats an empty blockReason in the
      // transcript.
      return anomalyOutcome();
    }
    return { decision: "deny", code: denyCode(reason), reason, relaxable: true };
  }
  return anomalyOutcome();
}

function anomalyOutcome(): Outcome {
  return {
    decision: "block",
    code: "evaluator_unavailable",
    reason: EVALUATOR_UNAVAILABLE_BLOCK,
    relaxable: true,
  };
}

// allowCode derives the receipt code for an exit-0 allow from the stable
// render prefixes of internal/shadow (translate.go's three allow rows:
// ok, shadow, not_configured). These strings are pinned by Go-side tests
// (TestShadowNeverTouchesNetwork, cli-design.md delta 2); if the Go renders
// ever change, this mapping must change with them — the coupling is
// documented in docs/openclaw-support.md.
function allowCode(reason: string): string {
  if (reason.startsWith("principia is in shadow mode")) return "shadow";
  if (reason.startsWith("no policy pack is pinned yet")) return "not_configured";
  return "ok";
}

// denyCode derives the receipt code for an exit-0 deny: translate.go's
// extraction-failure deny renders the stable prefix "principia could not
// classify this call"; every other deny is policy_violation.
function denyCode(reason: string): string {
  if (reason.startsWith("principia could not classify this call")) return "extraction_failed";
  return "policy_violation";
}

// parseBlockCode pulls the receipt code out of check's stderr line
// ("principia: call blocked (<code>): <detail>" — internal/evaluate
// failClosed's format). "unknown" only if the format ever drifts.
function parseBlockCode(line: string): string {
  const m = /^principia: call blocked \(([a-z_]+)\):/.exec(line);
  return m ? m[1] : "unknown";
}

// settle records the observe line FIRST (§5.1: every branch records, then
// decides), then maps the outcome to the returned decision: allow →
// undefined; deny/anomaly → block, relaxed to undefined in observe mode —
// exit-2 fail-closed rows, cancelled, and misconfigured are never relaxed
// (each Outcome carries its relaxable flag from the source row; see the
// Outcome comment for why the flag is not inferred from the code string).
function settle(
  cfg: GateConfig,
  event: GateEvent,
  ctx: GateContext,
  logger: GateLogger,
  outcome: Outcome,
): GateResult | undefined {
  if (cfg.observeMode) {
    recordObserve(cfg, event, ctx, outcome, logger);
    if (outcome.relaxable) return undefined;
  }
  if (outcome.decision === "allow") return undefined;
  return { block: true, blockReason: outcome.reason ?? "" };
}

// recordObserve writes the §5.1 JSONL line: observeLogPath (append) when
// set, otherwise the gateway logger — never both absent and silent.
function recordObserve(
  cfg: GateConfig,
  event: GateEvent,
  ctx: GateContext,
  outcome: Outcome,
  logger: GateLogger,
): void {
  const line = JSON.stringify({
    ts: new Date().toISOString(),
    tool: event.toolName,
    decision: outcome.decision,
    code: outcome.code,
    session: ctx.sessionId,
  });
  if (cfg.observeLogPath) {
    try {
      appendFileSync(cfg.observeLogPath, line + "\n");
      return;
    } catch (err) {
      logger.error(`principia-gate: observe log write failed (${String(err)}): ${line}`);
      return;
    }
  }
  logger.info(line);
}
