// principia — policy enforcement + receipts for local AI coding agents.
//
// Phase 1 (docs/cli-design.md §12): `check` — the enforcement seam — and
// `status`. `login`/`packs` wait on backend §4.3/§4.4; `sync`'s command
// surface waits on §4.5/§4.6 (the consent + watermark core is built in
// internal/cli and internal/receipts).
package main

import (
	"fmt"
	"os"

	"github.com/PrincipiaOS/principia-agent-kit/internal/cli"
)

// Injected at release build time by GoReleaser (-X flags; exgress pattern).
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	os.Exit(route(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// route is the subcommand dispatch. Usage errors exit 2 — the same
// fail-closed default as the hook path (never a code path that allows
// without a verdict).
func route(args []string, stdin, stdout, stderr *os.File) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "check":
		// Post-check args (--agent/--trigger) are forwarded; parsing and
		// validation live inside RunCheck so a bad value reaches the §9
		// translation and lands as exit 2 WITH a receipt (route has no
		// pipeline to write one). Unknown flags are the usage-error class
		// handled by RunCheck itself, same as the unknown-command default
		// below: exit 2, no receipt.
		return cli.RunCheck(args[1:], stdin, stdout, stderr)
	case "status":
		return cli.RunStatus(stdout)
	case "--version", "-v", "version":
		fmt.Printf("principia %s (commit %s, built %s)\n", version, commit, date)
		return 0
	case "--help", "-h", "help":
		usage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "principia: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w *os.File) {
	fmt.Fprintf(w, `principia %s — policy enforcement + receipts for local AI coding agents

usage:
  principia check     PreToolUse hook: hook JSON on stdin → verdict; exit codes per cli-design.md §9
      [--agent <slug>]     host identity on the evaluate request + receipt
                           (default claude-code; env PRINCIPIA_AGENT)
      [--trigger <value>]  run-trigger claim: user|cron|heartbeat|memory;
                           unknown values are dropped, never blocked
                           (env PRINCIPIA_TRIGGER)
  principia status    pairing, pinned policy, quota (429s observed), buffer, coverage
  principia version

not built yet (waiting on backend increments):
  login, packs       device pairing + pack catalog (backend §4.4/§4.3)
  sync               receipt upload (backend §4.5/§4.6); consent + watermark core are in place
  run, mcp serve     M2

docs: docs/cli-design.md
`, version)
}
