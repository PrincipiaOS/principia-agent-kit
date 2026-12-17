# principia agent-kit

`principia` — policy enforcement, receipts, and starter-pack pinning for
**local AI coding agents** (Claude Code first). The CLI takes the exgress
gateway's role for individuals: extract each tool call's arguments, get a
verdict from the Principia evaluator **before** the call happens, and record
a tamper-evident receipt you can sync to your portal ledger.

Part of [Principia](https://principiaos.com) — the deterministic policy and
receipts layer *outside* the agent.

## Doors

- **Claude Code plugin** (PreToolUse hooks + slash commands) — M1
- **`principia` CLI** (`check`, `login`, `packs`, `sync`, `status`) — M1
- **stdio MCP gateway** (`principia mcp serve`) — M2

## Install

```sh
brew install mgowtam/tap/principia
```

(Tap moves to `principiaos/tap` when that GitHub org exists.)

## Status

Pre-release bootstrap (Phase 0). **Repo is private during development** — it
flips public at launch (nothing tested yet; the design doc is pre-launch
work). Build order and design:
[docs/cli-design.md](docs/cli-design.md) — reviewed 2026-12-17 (eng review,
scope accepted as-is; 3 approved decisions recorded in its ledger).

Unconfigured, the CLI runs in **shadow mode**: receipts stay local, nothing
blocks, arguments never leave the machine.

## Security

Release artifacts carry build provenance (`actions/attest-build-provenance`).
Design commitments (docs/cli-design.md §9–§10, not yet built): the plugin will
run one binary per hook with no shell interpolation of tool-call content, and
the CLI will never handle user or third-party credentials — only the two
minted keys (`cpk_` control-plane, `evt_` evaluator), stored in the OS
keychain.

## License

[Apache-2.0](LICENSE)
