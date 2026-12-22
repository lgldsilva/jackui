package downloads

import (
	"context"
	"errors"
	"path/filepath"
)

// DestinationCheck reports whether the account may write a download into
// base[/subdir] right now. arr marks the shared *arr auto-promote tree, which
// has no per-account root.
type DestinationCheck func(ctx context.Context, userID int, base, subdir string, arr bool) bool

// A queued row can outlive the access it was created with, so every step that
// touches the destination asks again instead of trusting the create-time check.
var errDestinationDenied = errors.New("download destination is no longer permitted")

// authorizedBase returns the parent directory the download writes into and
// whether the account may still use it.
func (w *Worker) authorizedBase(ctx context.Context, d Download) (string, bool) {
	base, arr := w.completionTarget(d)
	return base, w.targetAllowed(ctx, d, base, arr, "")
}

// resolvedAllowed is authorizedBase once metadata named the per-torrent
// folder: the directory about to be created (or moved into) is part of the
// question.
func (w *Worker) resolvedAllowed(ctx context.Context, d Download, name string) bool {
	base, arr := w.completionTarget(d)
	return w.targetAllowed(ctx, d, base, arr, name)
}

// targetAllowed hands the policy the same pieces the worker joins: a picked
// destination stays split into its registered base and the stored subfolder.
func (w *Worker) targetAllowed(ctx context.Context, d Download, base string, arr bool, name string) bool {
	if w.downloadAllowed == nil {
		return true
	}
	root, sub := base, ""
	if d.DestBase != "" {
		root, sub = d.DestBase, cleanDestSubdir(d.DestSubdir)
	}
	if name != "" && base != "" {
		sub = filepath.Join(sub, sanitizeFolderName(name))
	}
	return w.downloadAllowed(ctx, d.UserID, root, filepath.ToSlash(sub), arr)
}

// pathAllowed asks about one exact path the row did not derive from its own
// settings: a destination frozen by an earlier run, or another row's file.
func (w *Worker) pathAllowed(ctx context.Context, d Download, path string) bool {
	return w.downloadAllowed == nil || w.downloadAllowed(ctx, d.UserID, path, "", w.inArrTree(d, path))
}

// inArrTree: an *arr row's path inside the shared tree is judged by the
// common-folder rules, like the destination that put it there.
func (w *Worker) inArrTree(d Download, path string) bool {
	if d.Source != SourceArr || d.DestBase != "" || w.sharedDir == "" {
		return false
	}
	rel, err := filepath.Rel(w.sharedDir, path)
	return err == nil && filepath.IsLocal(rel)
}

// checkResolvedTarget fails (or retries) the init when the named folder is
// refused; nothing is wanted from the swarm yet at this point.
func (w *Worker) checkResolvedTarget(ctx context.Context, d Download, name string) bool {
	if w.resolvedAllowed(ctx, d, name) {
		return true
	}
	w.failOrRetry(ctx, d, loadFailure(errDestinationDenied))
	return false
}

// groupDestinationAllowed pre-flights every member before the shared torrent
// is opened: one refused sibling stops the whole unit.
func (w *Worker) groupDestinationAllowed(ctx context.Context, g Group) bool {
	return w.rowsAllowed(ctx, g.Members, "")
}

type destinationKey struct {
	userID                      int
	base, subdir, src, category string
}

// rowsAllowed checks each DISTINCT destination once: a pack's rows share one,
// and the policy answer costs database round trips.
func (w *Worker) rowsAllowed(ctx context.Context, rows []Download, name string) bool {
	if w.downloadAllowed == nil {
		return true
	}
	seen := make(map[destinationKey]bool, 1)
	for _, d := range rows {
		k := destinationKey{d.UserID, d.DestBase, d.DestSubdir, d.Source, d.Category}
		if seen[k] {
			continue
		}
		seen[k] = true
		if !w.resolvedAllowed(ctx, d, name) {
			return false
		}
	}
	return true
}
