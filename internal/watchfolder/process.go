package watchfolder

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
)

// outcome is what happened to an item; the file then moves accordingly.
type outcome struct {
	state       string // StateAdded, StateDuplicate, StateHeld or StateFailed
	reason      Reason
	failedFiles int
	item        Item
	alias       Alias
}

// run processes one claimed file. An infrastructure error leaves it in
// _processing for the next scan.
func (w *Worker) run(ctx context.Context, root *os.Root, owner int, j job) {
	oc, err := w.process(ctx, root, owner, j)
	if err != nil {
		log.Printf("watchfolder: %q stays in _processing (will retry): %v", j.route.Name, err)
		return
	}
	if oc == nil {
		return // busy: another drop of the same torrent is still in flight
	}
	if err := w.finish(ctx, root, owner, j, *oc); err != nil {
		log.Printf("watchfolder: %q stays in _processing (will retry the move): %v", j.route.Name, err)
	}
}

// process decides j's outcome, recording it in the ledger before the file
// moves. nil, nil means "leave it for a later scan".
func (w *Worker) process(ctx context.Context, root *os.Root, owner int, j job) (*outcome, error) {
	alias, known := w.cfg.Aliases[j.route.Alias]
	if row, ok, err := w.cfg.Ledger.ByToken(ctx, j.token); err != nil {
		return nil, err
	} else if ok && row.final() {
		return &outcome{state: row.State, reason: row.Reason, failedFiles: row.FailedFiles, alias: alias,
			item: Item{InfoHash: row.InfoHash, TotalSize: row.TotalSize, FileCount: row.FileCount}}, nil
	}
	if !known {
		return failed(ReasonUnknownAlias, alias), nil
	}
	alias, err := w.resolveLocal(ctx, owner, alias)
	if err != nil {
		return nil, err
	}
	it, err := readItem(ctx, root, j.path, w.cfg.TrackerAllowed)
	var ie itemError
	if errors.As(err, &ie) {
		return failed(ie.reason, alias), nil
	}
	if err != nil {
		return nil, err
	}
	if r := w.precheck(alias, j.route, it); r != "" {
		return failed(r, alias), nil
	}
	return w.claimAndAdd(ctx, root, owner, j, alias, it)
}

// ErrDestinationUnknown is what Config.Resolve returns (wrapped) when the
// destination could not be checked at all, as opposed to checked and refused.
var ErrDestinationUnknown = errors.New("destination could not be checked")

// resolveLocal re-checks a local alias' destination for this owner. A
// destination that could not be checked, or a refusal while the owner itself
// cannot be read (a database hiccup), is infrastructure: the file waits
// instead of failing destination_invalid.
func (w *Worker) resolveLocal(ctx context.Context, owner int, a Alias) (Alias, error) {
	if a.drive() || w.cfg.Resolve == nil {
		return a, nil
	}
	if a.Base == "" {
		a.BadDest = true // never the default download dir
		return a, nil
	}
	base, sub, err := w.cfg.Resolve(owner, a.Base, a.Subdir)
	if errors.Is(err, ErrDestinationUnknown) {
		return a, err
	}
	if err != nil || base == "" {
		if _, oerr := w.cfg.Owner(ctx); oerr != nil {
			return a, oerr
		}
		a.BadDest = true
		return a, nil
	}
	a.Base, a.Subdir, a.BadDest = base, sub, false
	return a, nil
}

// precheck refuses what is known to fail before touching the ledger.
func (w *Worker) precheck(a Alias, r Route, it Item) Reason {
	switch {
	case r.Reason != "":
		return r.Reason
	case !a.drive() && a.BadDest:
		return ReasonDestinationInvalid
	case !a.drive():
		return ""
	case w.cfg.Drive == nil:
		return ReasonDriveDisabled
	case it.DocSize > publicationpieces.MaxMetainfoBytes:
		return ReasonDriveMetainfoLarge
	case it.FileCount > publicationpieces.MaxFiles:
		return ReasonDriveTooManyFiles
	}
	return ""
}

func (w *Worker) claimAndAdd(ctx context.Context, root *os.Root, owner int, j job, a Alias, it Item) (*outcome, error) {
	row := LedgerRow{InfoHash: it.InfoHash, Destination: a.destination(), Alias: a.Name, Token: j.token, ProcessingPath: j.path,
		FileName: j.route.Name, Subdir: j.route.Subdir(), Modifiers: j.route.Modifiers(), OwnerID: owner,
		TotalSize: it.TotalSize, FileCount: it.FileCount}
	alive := func(p string) bool {
		_, err := root.Lstat(p)
		return !errors.Is(err, fs.ErrNotExist) // unsure → alive (never steal a live claim)
	}
	got, out, err := w.cfg.Ledger.Claim(ctx, row, alive)
	switch {
	case err != nil:
		return nil, err
	case out == claimBusy:
		return nil, nil
	case out == claimDuplicate:
		return &outcome{state: StateDuplicate, item: it, alias: a}, nil
	case got.final():
		return &outcome{state: got.State, reason: got.Reason, failedFiles: got.FailedFiles, item: it, alias: a}, nil
	}
	// Only a drop this scan owns writes the node's metainfo cache: a
	// duplicate must not swap the trackers of a torrent already there.
	if it.Meta != nil {
		if err := w.cfg.Metainfo.SaveMetainfo(it.Meta); err != nil {
			return nil, err
		}
	}
	switch {
	case a.drive() && j.route.held():
		return w.hold(ctx, j, a, it)
	case a.drive():
		return w.addDrive(ctx, owner, driveRun{token: j.token, subdir: j.route.Subdir(), seed: j.route.Seed, wasCalled: got.BackendCalled}, a, it)
	}
	return w.addLocal(ctx, owner, j, a, it)
}

func failed(r Reason, a Alias) *outcome { return &outcome{state: StateFailed, reason: r, alias: a} }

// failInPlace fails a file that is not claimed (its location is invalid):
// straight to _failed, no ledger row (nothing about it was parsed).
func (w *Worker) failInPlace(ctx context.Context, root *os.Root, rel string, r Route, reason Reason, token string, owner int) {
	name := r.Name
	if reason == ReasonBadFileName {
		name = safeFailedName(name, token)
	}
	j := job{path: rel, token: token, route: Route{Alias: r.Alias, Name: name}}
	if err := w.finish(ctx, root, owner, j, outcome{state: StateFailed, reason: reason, alias: w.cfg.Aliases[r.Alias]}); err != nil {
		log.Printf("watchfolder: cannot move %q to _failed: %v", rel, err)
	}
}

// safeFailedName is a usable name for a file whose own name is not: the
// first bytes that are valid UTF-8 without control characters, the token
// and the extension.
func safeFailedName(name, token string) string {
	ext := extOf(name)
	if len(ext) > 16 || !validFileName(ext) {
		ext = ""
	}
	base := []rune(cleanName(name[:len(name)-len(ext)], "file"))
	for len(string(base)) > 150 {
		base = base[:len(base)-1]
	}
	return string(base) + "." + token[:6] + ext
}
