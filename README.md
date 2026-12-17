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

**Phase 1 core is built** (2026-12-17): `principia check` (the §9
fail-closed pipeline with shadow mode and the no-pin guidance allow),
`principia status` (coverage + the 429s-observed quota form), the hook-spec
v0.2 wire types, per-tool extraction, and the receipts subsystem
(exgress-identical canonical hashing, hash-chained JSONL buffer, watermark,
consent core). `login`/`packs` wait on backend §4.3/§4.4; `sync`'s command
surface waits on §4.5/§4.6 (the consent + watermark core is built and
tested).

**Repo is private during development** — it flips public at launch. Build
order and design: [docs/cli-design.md](docs/cli-design.md) — reviewed
2026-12-17 (eng review, scope accepted as-is; 3 approved decisions recorded
in its ledger).

Unconfigured, the CLI runs in **shadow mode**: receipts stay local, nothing
blocks, arguments never leave the machine.

## Try it locally

```sh
go build -o /usr/local/bin/principia ./cmd/principia   # or anywhere on PATH

# Shadow mode (no credentials needed): allowed + labeled, receipted locally
echo '{"session_id":"s1","tool_name":"Write","tool_input":{"file_path":"src/main.go"},"cwd":"'$PWD'","hook_event_name":"PreToolUse"}' \
  | principia check; echo "exit=$?"

principia status        # pairing, policy, quota (429s observed), buffer, coverage
```

State lives at `~/.config/principia/config.toml` (the chain id — never
regenerated) and `~/.local/share/principia/receipts.jsonl` (the
hash-chained buffer); `PRINCIPIA_CONFIG_PATH` / `PRINCIPIA_DATA_HOME`
relocate them. Set `PRINCIPIA_EVALUATOR_TOKEN` to an `evt_` token to
exercise the keyed path (enforcement live; `no_policy_pinned` renders as
guidance until a pack is pinned) — the keychain store arrives with `login`.
The hook entry for Claude Code (fail-closed wrapper `principia check ||
exit 2`) ships with the plugin increment.

## Security

Release artifacts carry build provenance (`actions/attest-build-provenance`).
Design commitments (docs/cli-design.md §9–§10, not yet built): the plugin will
run one binary per hook with no shell interpolation of tool-call content, and
the CLI will never handle user or third-party credentials — only the two
minted keys (`cpk_` control-plane, `evt_` evaluator), stored in the OS
keychain.

## License

[Apache-2.0](LICENSE)
