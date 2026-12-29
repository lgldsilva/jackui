package downloadpurge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// removing keeps RemoveCopy and the removals of files apart: a removal takes its
// rows first, and until its files are gone nothing tells that they are going, so
// RemoveCopy could trust one of them as the copy that stays. Removals share it.
var removing sync.RWMutex

// copying makes two RemoveCopy calls wait for each other: each could delete the
// file the other one keeps.
var copying sync.Mutex

// HoldCopies tells RemoveCopy that rows are about to go and their files after them; end
// when the last file is gone. RemoveOwned does it on its own.
func HoldCopies() (end func()) {
	removing.RLock()
	return removing.RUnlock
}

// Copy is a file as it was when the caller read it. Path is absolute.
type Copy struct {
	Path string
	Info os.FileInfo
}

// CopyRemoval is what became of a deleted copy's record.
type CopyRemoval struct {
	Row    *downloads.Download // the finished download the file was; nil: none
	Last   bool                // nobody else has a download of Row's torrent
	RowErr error               // the file is gone, its download still listed
}

// ReasonOf returns the code of an error of CheckCopy or RemoveCopy.
func ReasonOf(err error) Reason { return reasonOf(downloads.Download{}, err) }

// CheckCopy returns why target may not be deleted, or kept not be the copy that
// stays; nil when RemoveCopy would do it now.
func (p *Purger) CheckCopy(target, kept Copy) error {
	_, err := p.examineCopies(target, kept)
	return err
}

// RemoveCopy deletes target, which the caller found equal to kept, with its finished
// download. Neither may be in use by anything else, by whatever name, and in doubt
// target stays: see copyFile.free. An error means it was not deleted.
func (p *Purger) RemoveCopy(ctx context.Context, target, kept Copy) (CopyRemoval, error) {
	copying.Lock()
	defer copying.Unlock()
	if !removing.TryLock() {
		return CopyRemoval{}, errRemoving
	}
	defer removing.Unlock()
	pair, err := p.examineCopies(target, kept)
	if err != nil {
		return CopyRemoval{}, err
	}
	if err := pair.unlink(ctx); err != nil {
		return CopyRemoval{}, err
	}
	if pair.own == nil {
		return CopyRemoval{}, nil
	}
	out := CopyRemoval{Row: pair.own}
	out.Last, out.RowErr = p.forget(*pair.own)
	return out, nil
}

// forget deletes the row of a file that is gone, and stops its torrent when no
// other row has it. An error means the row is still there.
func (p *Purger) forget(d downloads.Download) (last bool, err error) {
	rows, err := p.store.ListAllStrict(callCtx())
	if err != nil {
		return false, err
	}
	if _, err := p.store.DeleteScoped(callCtx(), d.UserID, d.ID, false); err != nil {
		return false, err
	}
	if now, err := p.store.ListAllStrict(callCtx()); err == nil {
		rows = now // with what was added meanwhile
	}
	refs := &dataRefs{hashes: map[string]bool{}}
	for _, o := range rows {
		if o.ID != d.ID {
			refs.hashes[strings.ToLower(o.InfoHash)] = true
		}
	}
	p.stopTorrents([]downloads.Download{d}, refs)
	return !refs.hashes[strings.ToLower(d.InfoHash)], nil
}

// copyPair is what one CheckCopy or RemoveCopy works on.
type copyPair struct {
	p            *Purger
	refs         *dataRefs
	target, kept *copyFile
	own          *downloads.Download // target's row
}

func (p *Purger) examineCopies(target, kept Copy) (*copyPair, error) {
	rows, err := p.store.ListAllStrict(callCtx())
	if err != nil {
		return nil, err
	}
	c := &copyPair{p: p, refs: p.newDataRefs(rows)}
	if c.target, err = c.at(target); err != nil {
		return nil, err
	}
	if c.kept, err = c.at(kept); err != nil {
		return nil, err
	}
	if err := c.refs.refresh(c.items()); err != nil {
		return nil, err
	}
	return c, c.free()
}

func (c *copyPair) at(f Copy) (*copyFile, error) {
	real, err := c.refs.roots.resolve(f.Path)
	if err != nil {
		return nil, err
	}
	names, err := namesOf(real)
	if err != nil {
		return nil, err
	}
	if real != f.Path {
		names = append(names, f.Path)
	}
	return &copyFile{Copy: f, real: real, names: names}, nil
}

// items makes refresh read what concerns both files: one row for each name, as if a
// download had it, and the ones that do.
func (c *copyPair) items() (out []item) {
	add := func(d downloads.Download) { out = append(out, item{res: &Result{Row: d}}) }
	for _, f := range []*copyFile{c.target, c.kept} {
		for _, name := range f.names {
			add(downloads.Download{ID: -1 - len(out), FilePath: name}) // no real row has such an id
		}
		for _, d := range f.owners {
			add(d)
		}
	}
	return out
}

// unlink looks at everything once more while nothing can change, and deletes target.
func (c *copyPair) unlink(ctx context.Context) error {
	release, err := c.p.claim(c.items(), c.refs)
	if err != nil {
		return err
	}
	defer release()
	if err := c.free(); err != nil {
		return err
	}
	if err := c.refs.stillClaimed(); err != nil {
		return err
	}
	folder, err := os.OpenRoot(filepath.Dir(c.target.real))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	return c.p.unlink(ctx, folder, filepath.Base(c.target.real), c.target.Info)
}

// free returns why the pair must stay as it is. Of target's rows only a finished
// download of this very file is no obstacle: a folder that is a download would be
// left with a hole (files picked one by one have a row each, and go like on the
// Downloads page). What stays may be part of any finished download.
func (c *copyPair) free() error {
	own, err := c.ownRow()
	if err != nil {
		return err
	}
	c.own = own
	if err := c.target.free(c.p, c.refs, func(d downloads.Download) bool { return own != nil && d.ID == own.ID && finished(d) }); err != nil {
		return err
	}
	if err := c.kept.free(c.p, c.refs, finished); err != nil {
		return err
	}
	return c.kept.outlives(c.refs)
}

func finished(d downloads.Download) bool { return d.Status == downloads.StatusCompleted }

// ownRow returns the finished download that is target itself, nil for none. With
// two of them the file is somebody else's too.
func (c *copyPair) ownRow() (own *downloads.Download, err error) {
	rows := c.refs.at[idOf(c.target.Info)]
	for _, name := range c.target.names {
		rows = append(rows[:len(rows):len(rows)], c.refs.byPath[name]...)
	}
	for _, d := range rows {
		switch {
		case !finished(d):
			return nil, inUseBy(d.ID)
		case own != nil && own.ID != d.ID:
			return nil, inUseBy(d.ID)
		}
		own = &d
	}
	return own, nil
}
