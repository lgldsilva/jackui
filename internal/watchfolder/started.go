package watchfolder

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
)

// maxStartsPerScan bounds the started items one scan runs (each may take
// up to driveItemTimeout); the rest wait for the next scan.
const maxStartsPerScan = 5

// runStarted publishes the held items their owners started from Downloads.
// Their files already left the folder: only the ledger and the owner hear
// of the outcome. An infrastructure error leaves the item started (retried
// next scan, bounded by maxDriveAttempts).
func (w *Worker) runStarted(ctx context.Context, deadline time.Time) {
	rows, err := w.cfg.Ledger.Started(ctx, maxStartsPerScan)
	if err != nil {
		log.Printf("watchfolder: cannot list started items: %v", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil || w.cfg.Now().After(deadline) {
			return
		}
		oc, err := w.startOne(ctx, row)
		if errors.Is(err, errNotRunnable) {
			continue // discarded meanwhile
		}
		if err != nil {
			log.Printf("watchfolder: started %q stays queued (will retry): %v", row.FileName, err)
			continue
		}
		w.tell(ctx, row.OwnerID, startedJob(row), *oc)
	}
}

// startOne runs one started item through the same Drive path as a drop.
// Its alias must still name the same Drive destination: one edited since
// the drop fails it (drop the file again for the new destination).
func (w *Worker) startOne(ctx context.Context, row LedgerRow) (*outcome, error) {
	a, ok := w.cfg.Aliases[row.Alias]
	it := Item{InfoHash: row.InfoHash, Name: row.FileName, Magnet: row.Magnet, TotalSize: row.TotalSize, FileCount: row.FileCount}
	switch {
	case !ok || !a.drive():
		return w.record(ctx, row.Token, &outcome{state: StateFailed, reason: ReasonUnknownAlias, item: it, alias: a})
	case a.destination() != row.Destination:
		return w.record(ctx, row.Token, &outcome{state: StateFailed, reason: ReasonDestinationInvalid, item: it, alias: a})
	case w.cfg.Drive == nil:
		return w.record(ctx, row.Token, &outcome{state: StateFailed, reason: ReasonDriveDisabled, item: it, alias: a})
	}
	run := driveRun{token: row.Token, subdir: row.Subdir, seed: row.Seed, wasCalled: row.BackendCalled}
	return w.addDrive(ctx, row.OwnerID, run, a, it)
}

// startedJob rebuilds what a notification needs from a ledger row.
func startedJob(row LedgerRow) job {
	r := Route{Alias: row.Alias, Name: row.FileName, Seed: row.Seed}
	if row.Subdir != "" {
		r.Folders = strings.Split(row.Subdir, "/")
	}
	return job{token: row.Token, route: r}
}
