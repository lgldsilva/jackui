package watchfolder

import (
	"context"
	"fmt"
	"log"
	"os"
	"path"
	"strings"
	"time"
)

// finish moves j's file to where its (already recorded) outcome sends it,
// then tells the owner. A failed move is returned (the file stays put and
// the next scan redoes only the move).
func (w *Worker) finish(ctx context.Context, root *os.Root, owner int, j job, oc outcome) error {
	var err error
	if oc.state == StateFailed {
		err = moveFailed(root, j, oc.reason)
	} else {
		err = w.moveDone(root, j, oc.state == StateDuplicate)
	}
	if err != nil {
		return err
	}
	pruneEmpty(root, path.Dir(j.path))
	w.tell(ctx, owner, j, oc)
	return nil
}

// moveFailed moves j's file to _failed/ and writes its error note (a note
// that cannot be written is logged: the ledger still holds the reason).
func moveFailed(root *os.Root, j job, r Reason) error {
	tag := j.token[:6]
	dst, err := moveNoReplace(root, j.path, dirFailed, j.route.Name, tag)
	if err != nil {
		return err
	}
	if serr := writeSidecar(root, dst, r, tag); serr != nil {
		log.Printf("watchfolder: cannot write the error note for %q: %v", dst, serr)
	}
	return nil
}

// moveDone moves j's file to _done/<today>/ (owner-only: a .torrent may
// carry a tracker passkey), flagged when it was a duplicate.
func (w *Worker) moveDone(root *os.Root, j job, duplicate bool) error {
	name := j.route.Name
	if duplicate {
		name = strings.TrimSuffix(name, extOf(name)) + dupMarker + extOf(name)
	}
	day := path.Join(dirDone, w.cfg.Now().Format(time.DateOnly))
	if err := ensureDir(root, day, 0o700); err != nil {
		return err
	}
	_ = root.Chmod(day, 0o700)
	dst, err := moveNoReplace(root, j.path, day, name, j.token[:6])
	if err == nil {
		_ = root.Chmod(dst, 0o600)
	}
	return err
}

// tell logs and notifies the outcome. Only fixed reason codes, names and
// numbers are used: never a magnet, tracker or error text.
func (w *Worker) tell(ctx context.Context, owner int, j job, oc outcome) {
	short := oc.item.InfoHash
	if len(short) > 8 {
		short = short[:8]
	}
	log.Printf("watchfolder: %s %q (%s) alias=%s reason=%s", oc.state, j.route.Name, short, j.route.Alias, oc.reason)
	if w.cfg.Notify == nil {
		return
	}
	title, body := message(j, oc)
	if err := w.cfg.Notify.NotifyUserAt(ctx, owner, title, body, "/downloads"); err != nil {
		log.Printf("watchfolder: notify: %v", err)
	}
}

// message is the notification for an outcome.
func message(j job, oc outcome) (string, string) {
	name := oc.item.Name
	if name == "" {
		name = j.route.Name
	}
	where := j.route.Alias
	if sub := j.route.Subdir(); sub != "" {
		where += "/" + sub
	}
	switch oc.state {
	case StateFailed:
		return "Watch folder: failed", fmt.Sprintf("%s: %s", j.route.Name, oc.reason.Message())
	case StateDuplicate:
		return "Watch folder: already added", fmt.Sprintf("%s (dropped in %s) is already in Downloads; skipped.", name, where)
	}
	parts := []string{fmt.Sprintf("%s → %s", name, where)}
	if oc.item.TotalSize > 0 {
		parts = append(parts, humanBytes(oc.item.TotalSize))
	}
	if oc.item.FileCount > 0 {
		parts = append(parts, fmt.Sprintf("%d file(s)", oc.item.FileCount))
	}
	parts = append(parts, modifierLabels(j.route, oc.alias)...)
	if oc.alias.drive() && oc.item.TotalSize > 0 {
		parts = append(parts, fmt.Sprintf("about %d day(s) of Drive upload", uploadDays(oc.item.TotalSize)))
	}
	if oc.failedFiles > 0 {
		parts = append(parts, fmt.Sprintf("%d file(s) refused: %s", oc.failedFiles, oc.reason.Message()))
	}
	if oc.state == StateHeld || oc.state == StateStart {
		parts = append(parts, "waiting: start it from Downloads")
		return "Watch folder: held", strings.Join(parts, " · ")
	}
	return "Watch folder: added", strings.Join(parts, " · ")
}

// modifierLabels names the modifiers a notification reports.
func modifierLabels(r Route, a Alias) []string {
	var out []string
	switch {
	case r.Review && !a.drive():
		out = append(out, "paused for review")
	case r.Paused && !a.drive():
		out = append(out, "paused")
	}
	if r.Seed {
		out = append(out, "keeps seeding")
	}
	return out
}

// driveDailyBytes is Google Drive's upload quota per account and day.
const driveDailyBytes = 750_000_000_000

func uploadDays(size int64) int64 { return (size + driveDailyBytes - 1) / driveDailyBytes }

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}
