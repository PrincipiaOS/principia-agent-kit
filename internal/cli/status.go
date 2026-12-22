package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
	"github.com/PrincipiaOS/principia-agent-kit/internal/hookspec"
	"github.com/PrincipiaOS/principia-agent-kit/internal/receipts"
)

// coverageTailN is the §6.5 coverage window: the newest buffered calls.
const coverageTailN = 20

// RunStatus executes `principia status` (§6.5): pairing state, org, pinned
// policy (learned from receipts — the server stamps them), quota in the
// honest form (no usage surface exists until backend §4.5 ships — ledger
// R10, so 429s observed is the metric), buffer size, and coverage — the
// silent-no-enforcement detector.
func RunStatus(stdout io.Writer) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(stdout, "principia status: config unusable: %v\n", err)
		return 2
	}

	chainID, chainErr := cfg.EnsureChainID()

	lines := []string{"principia status"}

	// Pairing / credentials. `login` (backend §4.4) replaces the env
	// seam; until then the honest state is stated plainly.
	if token := config.EvaluatorToken(); token != "" {
		lines = append(lines, fmt.Sprintf("  credentials: evaluator token via %s (fingerprint %s)", config.EnvEvaluatorToken, fingerprint(token)))
	} else {
		lines = append(lines, "  credentials: not paired — shadow mode (calls allowed, receipted locally, never uploaded)")
	}

	if cfg.Organization != "" {
		lines = append(lines, fmt.Sprintf("  org:         %s", cfg.Organization))
	} else {
		lines = append(lines, "  org:         unknown (set by pairing)")
	}

	snap, err := receipts.Scan(cfg.BufferPath, cfg.WatermarkSeq, cfg.DroppedReceipts, coverageTailN)
	if err != nil {
		lines = append(lines, fmt.Sprintf("  buffer:      UNREADABLE — %v", err))
	} else {
		if snap.LastPolicyVersion != "" || snap.LastPolicyDigest != "" {
			lines = append(lines, fmt.Sprintf("  policy:      %s (digest %s) — as the evaluator last stamped it", orDash(snap.LastPolicyVersion), shortDigest(snap.LastPolicyDigest)))
		} else {
			lines = append(lines, "  policy:      nothing pinned yet (no evaluator response receipted)")
		}
		// Quota, in the only honest form (R10): no backend usage surface.
		lines = append(lines, fmt.Sprintf("  quota:       unknown until the backend exposes usage — 429s observed: %d", snap.QuotaBlocks))

		bufLine := fmt.Sprintf("  buffer:      %d receipts (%d bytes), %d unsynced, dropped: %d",
			snap.Count, snap.Bytes, snap.Unsynced, snap.DroppedFromConfig)
		if snap.LastSeq > 0 && chainErr == nil {
			bufLine += fmt.Sprintf(" (chain %s through seq %d)", chainID, snap.LastSeq)
		}
		if snap.TornTail {
			bufLine += " — torn trailing line detected"
		}
		lines = append(lines, bufLine)

		lines = append(lines, coverageLines(snap.Tail)...)
	}

	fmt.Fprintf(stdout, "%s\n", strings.Join(lines, "\n"))
	return 0
}

// coverageLines renders the coverage window: decided vs not-applicable vs
// the not-configured and failure states. An installed pack that decides
// nothing shows up here instead of pretending (launch plan §4.3).
func coverageLines(tail []receipts.Record) []string {
	if len(tail) == 0 {
		return []string{
			"  coverage:    no receipted calls yet",
			"  (coverage = share of recent calls a pinned policy actually decided; a silent pack shows here)",
		}
	}
	decided, notApplicable, unconfigured, other := 0, 0, 0, 0
	for _, rec := range tail {
		switch {
		case rec.Code == receipts.CodeShadow || rec.Code == receipts.CodeNotConfigured:
			unconfigured++
		case rec.Outcome == hookspec.OutcomeNotApplicable:
			notApplicable++
		case rec.Outcome == hookspec.OutcomePass,
			rec.Code == receipts.CodeOK || rec.Code == receipts.CodePolicyViolation:
			// Decided: D1's pass, denies (always decided), pre-D1
			// outcome-less allows, and any additive outcome value the CLI
			// does not know yet (an allow decided under some policy).
			decided++
		default:
			// Internal failures and extraction blocks are neither decided
			// nor not-applicable — counted separately, never silently.
			other++
		}
	}
	summary := fmt.Sprintf("  coverage:    of the last %d receipted calls — %d decided, %d not-applicable, %d not-configured/shadow",
		len(tail), decided, notApplicable, unconfigured)
	if other > 0 {
		summary += fmt.Sprintf(", %d failed/other", other)
	}
	return []string{
		summary,
		"  (a pinned pack that decides nothing shows as not-applicable here — the silent-no-enforcement detector)",
	}
}

// fingerprint renders the safe credential form (§10: fingerprints only,
// never full secrets — a short or malformed credential is never rendered
// at all, since that is exactly the case where a render could be the whole
// secret).
func fingerprint(token string) string {
	if len(token) < 16 {
		return "(credential set; too short to fingerprint)"
	}
	return token[:8] + "…" + token[len(token)-4:]
}

func shortDigest(digest string) string {
	if len(digest) > 15 {
		return digest[:15] + "…"
	}
	return digest
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
