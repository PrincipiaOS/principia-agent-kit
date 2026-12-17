// principia — policy enforcement + receipts for local AI coding agents.
//
// Phase-0 stub: the release pipeline needs a buildable binary; the real
// command set lands with the CLI build (docs/cli-design.md §6).
package main

import (
	"fmt"
	"os"
)

// Injected at release build time by GoReleaser (-X flags; exgress pattern).
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v", "version":
			fmt.Printf("principia %s (commit %s, built %s)\n", version, commit, date)
			return
		}
	}
	fmt.Printf("principia %s — policy enforcement + receipts for local AI coding agents\n", version)
	fmt.Println("no subcommands yet; see docs/cli-design.md for the build plan")
}
