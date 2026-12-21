// gate.test.ts — the §5.4 plugin tests: the §5.1 mapping table, params
// passthrough, abort handling, observe mode, misconfiguration guards, and
// the committed golden fixtures (capture-samples.jsonl). Runs under
// `cd openclaw-plugin && bun test` with the stub binary
// (PRINCIPIA_STUB_MODE); timeoutMs is the schema minimum (1000) so the
// hang case fits bun's default per-test timeout.

import { describe, expect, test } from "bun:test";
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import {
  EVALUATOR_UNAVAILABLE_BLOCK,
  type GateConfig,
  type GateContext,
  type GateEvent,
  type GateResult,
  registerGate,
  resolveConfig,
  runGate,
} from "../gate.ts";
import { fakeApi, type FakeLogLine } from "./fake-api.ts";

const STUB = join(import.meta.dir, "stub-principia.sh");
chmodSync(STUB, 0o755);

const FIXTURE = join(import.meta.dir, "fixtures", "capture-samples.jsonl");

const baseCfg = (overrides: Partial<GateConfig> = {}): GateConfig => ({
  binaryPath: STUB,
  workspaceDir: "/tmp/principia-test-workspace",
  timeoutMs: 1000,
  observeMode: false,
  missingKeys: [],
  ...overrides,
});

function stubEnv(mode: string): void {
  process.env.PRINCIPIA_STUB_MODE = mode;
}

// capturePaths mints a unique temp dir with stdin/argv capture targets so
// concurrent-adjacent tests never share stub state.
function capturePaths(): { stdin: string; argv: string; cleanup: () => void } {
  const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
  return {
    stdin: join(dir, "stdin.json"),
    argv: join(dir, "argv.txt"),
    cleanup: () => rmSync(dir, { recursive: true, force: true }),
  };
}

const ev = (toolName: string, params?: Record<string, unknown>): GateEvent => ({
  toolName,
  params,
});
const ctx = (overrides: Partial<GateContext> = {}): GateContext => ({
  sessionId: "sess-test-1",
  trigger: "user",
  ...overrides,
});

// TestPlumbingFixtures — the committed golden lines (§7): the exec/cron
// lines inlined in the spec plus the web_fetch/dispatch_action
// before_tool_call lines, verbatim from the Phase-A capture. The
// structural assertions (field names, trigger values, sessionKey shapes)
// are what these pin, not the id values.
function fixtureLines(): Array<Record<string, any>> {
  return readFileSync(FIXTURE, "utf8")
    .split("\n")
    .filter((line) => line.trim() !== "")
    .map((line) => JSON.parse(line));
}

describe("§5.1 mapping table", () => {
  test("exit-0 allow (quiet) → undefined: the call proceeds", async () => {
    stubEnv("allow");
    const result = await runGate(baseCfg(), ev("exec", { command: "echo hi" }), ctx(), consoleLike());
    expect(result).toBeUndefined();
  });

  test("exit-0 deny → block with the reason verbatim", async () => {
    stubEnv("deny");
    const result = (await runGate(baseCfg(), ev("exec", { command: "big-spend" }), ctx(), consoleLike())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe(
      "spend.cap.tier1 exceeded - keep the amount under 5000.00, or route to tier-1 approval",
    );
  });

  test("exit 2 → block with the check stderr line verbatim (trimmed)", async () => {
    stubEnv("fail");
    const result = (await runGate(baseCfg(), ev("exec", { command: "echo hi" }), ctx(), consoleLike())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe("principia: call blocked (quota_exceeded): monthly cap reached");
  });

  test("hang past the deadline → killed, then the anomaly block (never an allow)", async () => {
    stubEnv("hang");
    const started = Date.now();
    const result = (await runGate(baseCfg(), ev("exec", { command: "echo hi" }), ctx(), consoleLike())) as GateResult;
    expect(Date.now() - started).toBeLessThan(4000); // the 5s stub sleep was cut short by the 1s deadline
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe(EVALUATOR_UNAVAILABLE_BLOCK);
  });

  test("exit-0 garbage stdout → anomaly block", async () => {
    stubEnv("garbage");
    const result = (await runGate(baseCfg(), ev("exec", { command: "echo hi" }), ctx(), consoleLike())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe(EVALUATOR_UNAVAILABLE_BLOCK);
  });

  test("exit 1 (crash) → anomaly block", async () => {
    stubEnv("crash");
    const result = (await runGate(baseCfg(), ev("exec", { command: "echo hi" }), ctx(), consoleLike())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe(EVALUATOR_UNAVAILABLE_BLOCK);
  });

  test("spawn failure (binary missing) → anomaly block", async () => {
    stubEnv("allow"); // would allow if it could run — the point is it can't
    const result = (await runGate(
      baseCfg({ binaryPath: "/nonexistent/principia-binary" }),
      ev("exec", { command: "echo hi" }),
      ctx(),
      consoleLike(),
    )) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe(EVALUATOR_UNAVAILABLE_BLOCK);
  });

  test("deny envelope with an empty reason → malformed-envelope anomaly block", async () => {
    stubEnv("allow"); // mode unused; the raw envelope is driven via a temp script
    const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
    const script = join(dir, "empty-deny.sh");
    writeFileSync(
      script,
      '#!/bin/sh\ncat > /dev/null\nprintf \'{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny"}}\\n\'\n',
    );
    chmodSync(script, 0o755);
    try {
      const result = (await runGate(baseCfg({ binaryPath: script }), ev("exec"), ctx(), consoleLike())) as GateResult;
      expect(result.block).toBe(true);
      expect(result.blockReason).toBe(EVALUATOR_UNAVAILABLE_BLOCK);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe("canonical stdin + argv", () => {
  test("params pass through verbatim; numeric argument preserved as a token; unknown tool name preserved", async () => {
    stubEnv("allow");
    const paths = capturePaths();
    process.env.PRINCIPIA_STUB_STDIN_PATH = paths.stdin;
    process.env.PRINCIPIA_STUB_ARGS_PATH = paths.argv;
    try {
      const params = {
        id: "browser",
        args: { url: "https://example.com", retries: 3, ratio: 0.25 },
      };
      await runGate(baseCfg(), ev("dispatch_action", params), ctx({ sessionId: "sess-abc", trigger: undefined }), consoleLike());

      const canonical = JSON.parse(readFileSync(paths.stdin, "utf8"));
      expect(canonical).toEqual({
        session_id: "sess-abc",
        tool_name: "dispatch_action", // unknown OpenClaw tool name preserved end-to-end
        tool_input: params, // deep-equal, verbatim
        cwd: baseCfg().workspaceDir,
        hook_event_name: "PreToolUse",
      });
      // Numeric arguments survive as tokens through JSON round-trip (the
      // Go side re-pins this with json.Number).
      expect(canonical.tool_input.args.retries).toBe(3);
      expect(canonical.tool_input.args.ratio).toBe(0.25);

      const argv = readFileSync(paths.argv, "utf8").split("\n").filter(Boolean);
      expect(argv).toEqual(["check", "--agent", "openclaw"]); // no --trigger when ctx.trigger is absent
    } finally {
      delete process.env.PRINCIPIA_STUB_STDIN_PATH;
      delete process.env.PRINCIPIA_STUB_ARGS_PATH;
      paths.cleanup();
    }
  });

  test("ctx.trigger is forwarded verbatim as --trigger", async () => {
    stubEnv("allow");
    const paths = capturePaths();
    process.env.PRINCIPIA_STUB_ARGS_PATH = paths.argv;
    try {
      await runGate(baseCfg(), ev("exec", {}), ctx({ trigger: "cron" }), consoleLike());
      const argv = readFileSync(paths.argv, "utf8").split("\n").filter(Boolean);
      expect(argv).toEqual(["check", "--agent", "openclaw", "--trigger", "cron"]);
    } finally {
      delete process.env.PRINCIPIA_STUB_ARGS_PATH;
      paths.cleanup();
    }
  });

  test("params absent → tool_input arrives as an empty object", async () => {
    stubEnv("allow");
    const paths = capturePaths();
    process.env.PRINCIPIA_STUB_STDIN_PATH = paths.stdin;
    try {
      await runGate(baseCfg(), ev("exec"), ctx(), consoleLike());
      const canonical = JSON.parse(readFileSync(paths.stdin, "utf8"));
      expect(canonical.tool_input).toEqual({});
    } finally {
      delete process.env.PRINCIPIA_STUB_STDIN_PATH;
      paths.cleanup();
    }
  });
});

describe("abort signal", () => {
  test("pre-aborted call → cancelled block, subprocess never spawned", async () => {
    stubEnv("allow");
    const paths = capturePaths();
    process.env.PRINCIPIA_STUB_STDIN_PATH = paths.stdin;
    try {
      const controller = new AbortController();
      controller.abort();
      const result = (await runGate(
        baseCfg(),
        ev("exec", { command: "echo hi" }),
        ctx({ abortSignal: controller.signal }),
        consoleLike(),
      )) as GateResult;
      expect(result.block).toBe(true);
      expect(result.blockReason).toBe("principia: call cancelled");
      expect(existsSync(paths.stdin)).toBe(false); // never evaluated → never proceeds
    } finally {
      delete process.env.PRINCIPIA_STUB_STDIN_PATH;
      paths.cleanup();
    }
  });

  test("abort mid-flight kills the subprocess and blocks as cancelled", async () => {
    stubEnv("hang");
    const controller = new AbortController();
    const started = Date.now();
    const pending = runGate(
      baseCfg({ timeoutMs: 5000 }), // no deadline race: the abort does the killing
      ev("exec", { command: "echo hi" }),
      ctx({ abortSignal: controller.signal }),
      consoleLike(),
    );
    setTimeout(() => controller.abort(), 100);
    const result = (await pending) as GateResult;
    expect(Date.now() - started).toBeLessThan(3000);
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe("principia: call cancelled");
  });

  test("undefined abortSignal is guarded (no crash)", async () => {
    stubEnv("allow");
    const result = await runGate(baseCfg(), ev("exec", {}), { sessionId: "s", trigger: "user", abortSignal: undefined }, consoleLike());
    expect(result).toBeUndefined();
  });
});

describe("observe mode", () => {
  test("deny is recorded, then relaxed to undefined; the JSONL line carries the shape", async () => {
    stubEnv("deny");
    const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
    const logPath = join(dir, "observe.jsonl");
    try {
      const result = await runGate(
        baseCfg({ observeMode: true, observeLogPath: logPath }),
        ev("exec", { command: "echo hi" }),
        ctx({ sessionId: "sess-obs" }),
        consoleLike(),
      );
      expect(result).toBeUndefined(); // deny relaxed

      const lines = readFileSync(logPath, "utf8").split("\n").filter(Boolean);
      expect(lines.length).toBe(1);
      const line = JSON.parse(lines[0]);
      expect(Object.keys(line).sort()).toEqual(["code", "decision", "session", "tool", "ts"]);
      expect(line.tool).toBe("exec");
      expect(line.decision).toBe("deny");
      expect(line.code).toBe("policy_violation"); // derived from the deny reason
      expect(line.session).toBe("sess-obs");
      expect(new Date(line.ts).toISOString()).toBe(line.ts);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("exit-2 blocks survive observe mode (fail-closed rows are not §5.1 anomalies); the line still records the code", async () => {
    stubEnv("fail");
    const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
    const logPath = join(dir, "observe.jsonl");
    try {
      const result = (await runGate(
        baseCfg({ observeMode: true, observeLogPath: logPath }),
        ev("exec", {}),
        ctx(),
        consoleLike(),
      )) as GateResult;
      expect(result.block).toBe(true);
      expect(result.blockReason).toBe("principia: call blocked (quota_exceeded): monthly cap reached");
      const line = JSON.parse(readFileSync(logPath, "utf8").split("\n").filter(Boolean)[0]);
      expect(line.decision).toBe("block");
      expect(line.code).toBe("quota_exceeded");
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("allow is recorded with its receipt code; quiet allow → ok, shadow guidance → shadow", async () => {
    stubEnv("allow");
    const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
    const logPath = join(dir, "observe.jsonl");
    try {
      await runGate(baseCfg({ observeMode: true, observeLogPath: logPath }), ev("exec", {}), ctx(), consoleLike());
      stubEnv("allow_shadow");
      await runGate(baseCfg({ observeMode: true, observeLogPath: logPath }), ev("exec", {}), ctx(), consoleLike());
      const lines = readFileSync(logPath, "utf8").split("\n").filter(Boolean);
      expect(lines.length).toBe(2);
      expect(JSON.parse(lines[0])).toMatchObject({ decision: "allow", code: "ok" });
      expect(JSON.parse(lines[1])).toMatchObject({ decision: "allow", code: "shadow" });
    } finally {
      stubEnv("allow");
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("anomaly is relaxed too, with the evaluator_unavailable code", async () => {
    stubEnv("garbage");
    const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
    const logPath = join(dir, "observe.jsonl");
    try {
      const result = await runGate(
        baseCfg({ observeMode: true, observeLogPath: logPath }),
        ev("exec", {}),
        ctx(),
        consoleLike(),
      );
      expect(result).toBeUndefined();
      const line = JSON.parse(readFileSync(logPath, "utf8").split("\n").filter(Boolean)[0]);
      expect(line.decision).toBe("block");
      expect(line.code).toBe("evaluator_unavailable");
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("cancelled blocks even in observe mode (§5.1 step 4 is unconditional)", async () => {
    stubEnv("allow");
    const dir = mkdtempSync(join(tmpdir(), "principia-gate-test-"));
    const logPath = join(dir, "observe.jsonl");
    try {
      const controller = new AbortController();
      controller.abort();
      const result = (await runGate(
        baseCfg({ observeMode: true, observeLogPath: logPath }),
        ev("exec", {}),
        ctx({ abortSignal: controller.signal }),
        consoleLike(),
      )) as GateResult;
      expect(result.block).toBe(true);
      expect(result.blockReason).toBe("principia: call cancelled");
      const line = JSON.parse(readFileSync(logPath, "utf8").split("\n").filter(Boolean)[0]);
      expect(line).toMatchObject({ decision: "block", code: "cancelled" });
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  test("no observeLogPath → the logger carries the lines (never absent-and-silent)", async () => {
    stubEnv("deny");
    const logger = consoleLike();
    const result = await runGate(baseCfg({ observeMode: true }), ev("exec", {}), ctx(), logger);
    expect(result).toBeUndefined();
    expect(logger.lines.length).toBe(1);
    expect(logger.lines[0].level).toBe("info");
    const line = JSON.parse(logger.lines[0].message);
    expect(line).toMatchObject({ tool: "exec", decision: "deny", code: "policy_violation" });
  });
});

describe("§5.2 misconfiguration guards", () => {
  test("missing binaryPath → error logged at registration, every call blocks naming the key", async () => {
    const api = fakeApi({ workspaceDir: "/tmp/w" });
    registerGate(api);
    expect(api.state.logs).toHaveLength(1);
    expect(api.state.logs[0].level).toBe("error");
    expect(api.state.logs[0].message).toContain("binaryPath");

    const result = (await api.state.handler?.(ev("exec", { command: "echo hi" }), ctx())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe("principia: misconfigured: binaryPath is required");
  });

  test("missing workspaceDir → every call blocks naming the key", async () => {
    const api = fakeApi({ binaryPath: STUB });
    registerGate(api);
    const result = (await api.state.handler?.(ev("exec", {}), ctx())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe("principia: misconfigured: workspaceDir is required");
  });

  test("both keys missing → the block names the first key, the error names both", async () => {
    const api = fakeApi(undefined);
    registerGate(api);
    expect(api.state.logs[0].message).toContain("binaryPath");
    expect(api.state.logs[0].message).toContain("workspaceDir");
    const result = (await api.state.handler?.(ev("exec", {}), ctx())) as GateResult;
    expect(result.blockReason).toBe("principia: misconfigured: binaryPath is required");
  });

  test("misconfigured blocks are never relaxed by observe mode", async () => {
    const api = fakeApi({ observeMode: true });
    registerGate(api);
    const result = (await api.state.handler?.(ev("exec", {}), ctx())) as GateResult;
    expect(result.block).toBe(true);
    expect(result.blockReason).toBe("principia: misconfigured: binaryPath is required");
    // The guard routes through the observe branch: the line is recorded
    // (no log path → the logger carries it) AND the block still returns.
    const infoLines = api.state.logs.filter((l) => l.level === "info");
    expect(infoLines).toHaveLength(1);
    expect(JSON.parse(infoLines[0].message)).toMatchObject({ decision: "block", code: "misconfigured" });
  });

  test("a valid config registers exactly one before_tool_call handler and no error", () => {
    const api = fakeApi({ binaryPath: STUB, workspaceDir: "/tmp/w" });
    registerGate(api);
    expect(api.state.handler).toBeFunction();
    expect(api.state.logs).toHaveLength(0);
  });
});

describe("golden fixtures (capture-samples.jsonl)", () => {
  test("the four before_tool_call lines carry the phase-A structural facts", () => {
    const lines = fixtureLines();
    expect(lines).toHaveLength(4);
    for (const line of lines) {
      expect(line.hook).toBe("before_tool_call");
      expect(typeof line.toolName).toBe("string");
      expect(typeof line.params).toBe("object");
      expect(typeof line.ctx.sessionId).toBe("string");
      expect(typeof line.ctx.sessionKey).toBe("string");
      expect(["user", "cron"]).toContain(line.ctx.trigger);
    }

    const [execUser, dispatchAction, webFetch, execCron] = lines;

    // User-run exec: owner requester present, main session key.
    expect(execUser.toolName).toBe("exec");
    expect(execUser.ctx.trigger).toBe("user");
    expect(execUser.ctx.sessionKey).toBe("agent:main:main");
    expect(execUser.ctx.requester).toEqual({ senderIsOwner: true });
    expect(typeof execUser.params.command).toBe("string");

    // dispatch_action: the unclassified-tool class (Go side extracts it as
    // TOOL) — params carry id + args.
    expect(dispatchAction.toolName).toBe("dispatch_action");
    expect(typeof dispatchAction.params.id).toBe("string");

    // web_fetch: url-only params — host is a Go-side extraction product.
    expect(webFetch.toolName).toBe("web_fetch");
    expect(Object.keys(webFetch.params)).toEqual(["url"]);

    // Cron run: dedicated session key embedding job + run ids (the
    // session id IS the run-scoped id — free per-run receipt attribution);
    // requester absent ("missing fields are unproven" — never required).
    expect(execCron.ctx.trigger).toBe("cron");
    expect(execCron.ctx.sessionKey).toMatch(/^agent:main:cron:[0-9a-f-]{36}:run:[0-9a-f-]{36}$/);
    expect(execCron.ctx.sessionId).toBe(execCron.ctx.sessionKey.split(":run:")[1]);
    expect(execCron.ctx.requester).toBeUndefined();
  });

  test("each fixture line drives the real gate: trigger forwarded, session forwarded", async () => {
    stubEnv("allow");
    for (const line of fixtureLines()) {
      const paths = capturePaths();
      process.env.PRINCIPIA_STUB_ARGS_PATH = paths.argv;
      process.env.PRINCIPIA_STUB_STDIN_PATH = paths.stdin;
      try {
        const result = await runGate(
          baseCfg(),
          { toolName: line.toolName, params: line.params },
          { sessionId: line.ctx.sessionId, trigger: line.ctx.trigger },
          consoleLike(),
        );
        expect(result).toBeUndefined();
        const argv = readFileSync(paths.argv, "utf8").split("\n").filter(Boolean);
        expect(argv).toEqual(["check", "--agent", "openclaw", "--trigger", line.ctx.trigger]);
        const canonical = JSON.parse(readFileSync(paths.stdin, "utf8"));
        expect(canonical.session_id).toBe(line.ctx.sessionId);
        expect(canonical.tool_name).toBe(line.toolName);
        expect(canonical.tool_input).toEqual(line.params);
      } finally {
        delete process.env.PRINCIPIA_STUB_ARGS_PATH;
        delete process.env.PRINCIPIA_STUB_STDIN_PATH;
        paths.cleanup();
      }
    }
  });
});

describe("resolveConfig defaults", () => {
  test("absent keys default in code: timeoutMs 6000, observeMode false, no log path", () => {
    const cfg = resolveConfig(undefined);
    expect(cfg).toEqual({
      binaryPath: "",
      workspaceDir: "",
      timeoutMs: 6000,
      observeMode: false,
      observeLogPath: undefined,
      missingKeys: ["binaryPath", "workspaceDir"],
    });
  });

  test("timeoutMs is clamped to the schema bounds", () => {
    expect(resolveConfig({ timeoutMs: 50 }).timeoutMs).toBe(1000);
    expect(resolveConfig({ timeoutMs: 99999 }).timeoutMs).toBe(10000);
    expect(resolveConfig({ timeoutMs: 4000 }).timeoutMs).toBe(4000);
    expect(resolveConfig({ timeoutMs: "6000" }).timeoutMs).toBe(6000); // non-number → default
  });

  test("empty-string required keys count as missing; unknown keys are ignored (host validates the schema)", () => {
    const cfg = resolveConfig({ binaryPath: "  ", workspaceDir: "/w", observeMode: "yes" });
    expect(cfg.missingKeys).toEqual(["binaryPath"]);
    expect(cfg.observeMode).toBe(false); // non-boolean true-ish values do not enable observe mode
  });
});

// consoleLike is a GateLogger collecting into an array the tests can
// assert on.
function consoleLike(): { lines: FakeLogLine[] } & {
  info(message: string): void;
  error(message: string): void;
} {
  const lines: FakeLogLine[] = [];
  return {
    lines,
    info(message) {
      lines.push({ level: "info", message });
    },
    error(message) {
      lines.push({ level: "error", message });
    },
  };
}
