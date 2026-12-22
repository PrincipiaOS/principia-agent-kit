package cli

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/PrincipiaOS/principia-agent-kit/internal/config"
	"github.com/PrincipiaOS/principia-agent-kit/internal/receipts"
)

// Sync flow core (docs/cli-design.md §6.4, delta 8): consent gates the
// FIRST flush; `--yes` persists consent for scripting. The manual `sync`
// command itself lands with the backend increments (§4.5 caps, §4.6 ingest
// extension — the build-order note in §12); the consent gate and the
// watermark-advance core are built and tested now so the contract is
// pinned before the command exists.

// ConfirmSync renders the delta-8 consent line and returns whether the
// flush may proceed. alreadyConsented skips the prompt; assumeYes (the
// --yes flag) consents non-interactively; anything but an affirmative
// answer aborts calmly with the buffer untouched.
func ConfirmSync(bufferedCount int, assumeYes, alreadyConsented bool, stdin io.Reader, stdout io.Writer) (bool, error) {
	if alreadyConsented {
		return true, nil
	}
	if bufferedCount == 0 {
		fmt.Fprintln(stdout, "sync: no buffered receipts to upload.")
		return false, nil
	}
	if assumeYes {
		return true, nil
	}
	fmt.Fprintf(stdout, "sync will upload %d buffered call record(s) — extracted arguments included — to your principiaos.com ledger. Continue? [y/N] ", bufferedCount)
	answer, err := readAnswer(stdin)
	if err != nil {
		return false, nil // EOF/no TTY: calm abort, nothing uploaded
	}
	return answer, nil
}

func readAnswer(stdin io.Reader) (bool, error) {
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && line == "" {
		return false, err // no answer at all (EOF / no TTY)
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// PersistSyncConsent records the delta-8 consent decision in config.toml.
func PersistSyncConsent(cfg *config.Config) error {
	cfg.SyncConsented = true
	return cfg.Save()
}

// SyncCore flushes the buffer through the consent gate: returns false when
// consent was declined or there is nothing to upload (the caller renders
// the outcome). It opens the buffer session itself — the watermark cursor
// persists through the config the buffer carries. Upload failures surface
// with the watermark untouched (receipts.Flush enforces that; FR-A7).
func SyncCore(cfg *config.Config, up receipts.Uploader, assumeYes bool, stdin io.Reader, stdout io.Writer) (bool, error) {
	snap, err := receipts.Scan(cfg.BufferPath, cfg.WatermarkSeq, cfg.DroppedReceipts, 0)
	if err != nil {
		return false, fmt.Errorf("sync: buffer unreadable: %w", err)
	}
	ok, err := ConfirmSync(snap.Unsynced, assumeYes, cfg.SyncConsented, stdin, stdout)
	if err != nil || !ok {
		return false, err
	}
	if !cfg.SyncConsented {
		if err := PersistSyncConsent(cfg); err != nil {
			return false, fmt.Errorf("sync: could not persist consent: %w", err)
		}
	}
	chainID, err := cfg.EnsureChainID()
	if err != nil {
		return true, fmt.Errorf("sync: %w", err)
	}
	buf, err := receipts.Open(cfg.BufferPath, chainID, receipts.Options{Config: cfg, Watermark: cfg.WatermarkSeq})
	if err != nil {
		return true, fmt.Errorf("sync: %w", err)
	}
	defer buf.Close()
	res, err := receipts.Flush(buf, up, 100)
	if err != nil {
		return true, err
	}
	fmt.Fprintf(stdout, "sync: uploaded %d receipt(s); %d remain buffered.\n", res.Uploaded, res.Remaining)
	return true, nil
}
