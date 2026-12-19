// fake-api.ts — hand-rolled OpenClaw plugin-API fake for the gate tests:
// { on, pluginConfig, logger } with no SDK import (docs/openclaw-phase-b.md
// §5.4). registerGate() consumes it; the tests read the captured handler
// and log lines off `state`.

export interface FakeLogLine {
  level: "info" | "error";
  message: string;
}

export interface FakeApiState {
  handler?: (event: unknown, ctx: unknown) => unknown;
  logs: FakeLogLine[];
}

export interface FakeApi {
  pluginConfig: unknown;
  state: FakeApiState;
  // The structural GateApi surface:
  on(
    name: string,
    handler: (event: unknown, ctx: unknown) => unknown,
  ): void;
  logger: {
    info(message: string): void;
    error(message: string): void;
  };
}

export function fakeApi(pluginConfig: unknown): FakeApi {
  const state: FakeApiState = { logs: [] };
  return {
    pluginConfig,
    state,
    on(_name, handler) {
      if (state.handler) {
        throw new Error("fake-api: before_tool_call registered twice");
      }
      state.handler = handler;
    },
    logger: {
      info(message) {
        state.logs.push({ level: "info", message });
      },
      error(message) {
        state.logs.push({ level: "error", message });
      },
    },
  };
}
