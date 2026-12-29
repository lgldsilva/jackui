package downloadpurge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
)

const (
	// batch is how many files are examined, and then deleted, at a time: nothing may
	// start to use a downloaded file while a batch is being deleted.
	batch = 32
	// removeWait bounds the last steps of one file on a mount.
	removeWait = 10 * time.Second
	// heldWait bounds the question whether the database still holds the claim.
	heldWait = 5 * time.Second
)

// holdWait is how long torrents being opened may keep a claim waiting.
var holdWait = 3 * time.Second

// claimLimit is how long one claim may last: past it, the uses are read again.
var claimLimit = 5 * time.Second

// item is one file to delete: res is what becomes of its row's files.
type item struct {
	res  *Result
	f    dataFile
	own  string      // the folder that goes once empty
	info os.FileInfo // the file as its content was checked
}

func (it item) row() downloads.Download { return it.res.Row }

// process deletes what may be deleted of items. Reading content takes long, so the
// files are examined first, all of them because they prove one another, and looked
// at again, under a claim, when they go.
func (p *Purger) process(items []item, refs *dataRefs) {
	var ready []item
	for some := range slices.Chunk(items, batch) {
		ready = append(ready, p.examined(some, refs)...)
	}
	for some := range slices.Chunk(ready, batch) {
		p.take(some, refs)
	}
}

// examined returns the items whose content was checked; the others are settled.
func (p *Purger) examined(items []item, refs *dataRefs) (ready []item) {
	err := refs.refresh(items)
	for _, it := range items {
		if err == nil && refs.interrupted() {
			err = errInterrupted
		}
		fail := err
		if fail == nil {
			it.info, fail = p.examine(it, refs)
		}
		if fail != nil {
			it.settle(fail, refs)
			continue
		}
		ready = append(ready, it)
	}
	return ready
}

func (p *Purger) examine(it item, refs *dataRefs) (os.FileInfo, error) {
	root, rel, _, err := p.reach(it, refs)
	if err != nil {
		return nil, err
	}
	return refs.verify(it.f, root, rel)
}

// reach says where it is below which root, and what is there, or why it must stay.
func (p *Purger) reach(it item, refs *dataRefs) (root dataRoot, rel string, info os.FileInfo, err error) {
	if root, err = refs.rootFor(it.row(), it.f); err != nil {
		return root, "", nil, err
	}
	if rel, err = filepath.Rel(root.path, it.f.path); err != nil {
		return root, "", nil, err
	}
	info, err = p.checkFile(it.row(), it.f, filepath.Join(root.real, rel), refs)
	return root, rel, info, err
}

// take deletes the examined items, all of them under one claim unless it gets old.
func (p *Purger) take(items []item, refs *dataRefs) {
	release, claimed := func() { /* nothing held yet */ }, time.Time{}
	defer func() { release() }()
	for i, it := range items {
		if refs.interrupted() {
			it.settle(errInterrupted, refs)
			continue
		}
		if time.Since(claimed) > claimLimit {
			release()
			release = func() { /* let go already, should the claim panic */ }
			var err error
			if release, err = p.claim(items[i:], refs); err != nil {
				release = func() { /* nothing held */ }
				for _, left := range items[i:] {
					left.settle(err, refs)
				}
				return
			}
			claimed = time.Now()
		}
		err := p.removeFile(it, refs)
		if missing(err) && !refs.roots.isLocal(it.f.path) {
			err = errOffline // it was there a moment ago: more likely the disk went than the file
		}
		it.settle(err, refs)
	}
}

// claim keeps every other use of downloaded files from starting until release is
// called, and reads the ones there are. Links, adds, publications and stored moves
// wait in the database, moves of this process in the tracker, torrents in the
// client; always claimed in this order.
func (p *Purger) claim(items []item, refs *dataRefs) (release func(), err error) {
	h, claimed := &held{}, false
	release = func() { h.letGo(); refs.claim = nil }
	defer func() {
		if !claimed { // also when something panics
			release()
		}
	}()
	if err := p.claimInto(h, items, refs); err != nil {
		return nil, err
	}
	claimed = true
	return release, nil
}

func (p *Purger) claimInto(h *held, items []item, refs *dataRefs) error {
	claim, err := p.store.ClaimFiles(refs.limited())
	if err != nil {
		return err
	}
	if !h.add(claim.Release) {
		return errTooLong
	}
	refs.claim = claim
	if p.moves != nil && !h.add(p.moves.Freeze()) {
		return errTooLong
	}
	if p.streamer != nil {
		release, ok := p.streamer.HoldAdds(holdWait)
		if !ok {
			return errBusy
		}
		if !h.add(release) {
			return errTooLong
		}
	}
	return refs.refresh(items)
}

// removeFile deletes an examined file if it is still the one examined and nothing
// uses it, then the folders it leaves empty, up to its torrent's own.
func (p *Purger) removeFile(it item, refs *dataRefs) error {
	root, rel, info, err := p.reach(it, refs)
	if err != nil {
		return err
	}
	if !unchanged(info, it.info) {
		return errReplaced
	}
	if err := refs.stillClaimed(); err != nil {
		return err
	}
	_, err = onDisk(refs.roots, it.f.path, removeWait, func(ctx context.Context) (struct{}, error) {
		dir, err := os.OpenRoot(root.real)
		if err != nil {
			return struct{}{}, err
		}
		defer func() { _ = dir.Close() }()
		if err := p.unlink(ctx, dir, rel, it.info); err != nil {
			return struct{}{}, err
		}
		for up := filepath.Dir(it.f.path); it.own != "" && within(up, it.own) && !refs.container(up); up = filepath.Dir(up) {
			if rel, _ := filepath.Rel(root.path, up); removeFolder(dir, rel) != nil {
				break // not empty
			}
		}
		return struct{}{}, nil
	})
	if errors.Is(err, boundedfs.ErrTimeout) {
		refs.goneDown(it.row())
	}
	return err
}

// reads is the ctx of one read: through the claim while there is one.
func (r *dataRefs) reads() context.Context {
	if r.claim != nil {
		return r.claim.Reads(r.limited())
	}
	return r.limited()
}

func (r *dataRefs) limited() context.Context {
	if r.until.IsZero() {
		return callCtx()
	}
	ctx, cancel := context.WithDeadline(callCtx(), r.until)
	_ = cancel // as in callCtx
	return ctx
}

// stillClaimed asks the database: with the connection the claim is gone too.
func (r *dataRefs) stillClaimed() error {
	ctx, cancel := context.WithTimeout(r.limited(), heldWait)
	defer cancel()
	return r.claim.Held(ctx)
}

// settle records what became of the file: nil means it was deleted.
func (it item) settle(err error, refs *dataRefs) {
	switch {
	case err == nil:
		it.res.Deleted++
	case missing(err):
	case errors.Is(err, errNotOurs), refs.absent(it.f, err):
		it.res.note(err)
	default:
		it.res.keep(1, err)
	}
}

// onDisk runs fn, bounded unless path is on a local root: a slow local disk is
// waited for, a mount that hangs is not.
func onDisk[T any](r dataRoots, path string, limit time.Duration, fn func(ctx context.Context) (T, error)) (T, error) {
	if r.isLocal(path) {
		return fn(context.Background())
	}
	return boundedfs.Do(limit, fn)
}
