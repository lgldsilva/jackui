package downloadpurge

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// Copy is a file as it was when the caller read it. Path is absolute.
type Copy struct {
	Path string
	Info os.FileInfo
}

// CopyRemoval is what became of a deleted copy's record.
type CopyRemoval struct {
	Row    *downloads.Download // the finished download the file was; nil: none any more
	Last   bool                // nobody else has a download of Row's torrent
	RowErr error               // the file is gone, but its download is still listed or its torrent may still run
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
// target stays: see copyFile.free. An error means it was not deleted, but for
// ErrUnsettled: then it may be, now or later. Looking at every
// download takes as long as the disks do, so only the last look, at what changed since,
// keeps removals of files waiting (see alone).
func (p *Purger) RemoveCopy(ctx context.Context, target, kept Copy) (CopyRemoval, error) {
	pair, err := p.examineCopies(target, kept)
	if err != nil {
		return CopyRemoval{}, err
	}
	err = alone(func(s *section) error {
		s.late = func() {
			log.Printf("downloads: duplicate %q was deleted late", target.Path)
			if pair.own != nil {
				p.forget(*pair.own)
			}
		}
		return pair.unlink(ctx, s)
	})
	if err != nil {
		return CopyRemoval{}, err // pair may still be in use
	}
	if pair.own == nil {
		return CopyRemoval{}, nil
	}
	return p.forget(*pair.own), nil
}

// forget deletes the row of a file that is gone, and stops its torrent when no
// other row has it. A row that is something else by now stays as it is.
func (p *Purger) forget(d downloads.Download) CopyRemoval {
	gone, err := p.store.DeleteUnchanged(callCtx(), d)
	if err != nil {
		return CopyRemoval{Row: &d, RowErr: err}
	}
	if gone == nil {
		return CopyRemoval{}
	}
	rows, err := p.store.ListAllStrict(callCtx()) // with what was added meanwhile
	if err != nil {
		return CopyRemoval{Row: &d, RowErr: fmt.Errorf("its torrent was left as it is: %w", err)}
	}
	refs := &dataRefs{hashes: map[string]bool{}}
	for _, o := range rows {
		refs.hashes[strings.ToLower(o.InfoHash)] = true
	}
	p.stopTorrents([]downloads.Download{d}, refs)
	return CopyRemoval{Row: &d, Last: !refs.hashes[strings.ToLower(d.InfoHash)]}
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
	resolved, err := c.refs.roots.resolve(f.Path)
	if err != nil {
		return nil, err
	}
	names, err := namesOf(resolved)
	if err != nil {
		return nil, err
	}
	if resolved != f.Path {
		names = append(names, f.Path)
	}
	return &copyFile{Copy: f, real: resolved, names: names}, nil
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

// unlink looks at both files once more while nothing can change, with every row
// that is not as it was, and deletes target.
func (c *copyPair) unlink(ctx context.Context, s *section) error {
	c.refs.within = s.ctx
	if err := c.p.claimInto(&s.held, c.items(), c.refs); err != nil {
		return err
	}
	rows, err := c.p.store.ListAllStrict(c.refs.reads())
	if err != nil {
		return err
	}
	for _, d := range rows {
		c.refs.add(d)
	}
	if err := c.free(); err != nil {
		return err
	}
	folder, err := os.OpenRoot(filepath.Dir(c.target.real))
	if err != nil {
		return err
	}
	defer func() { _ = folder.Close() }()
	return c.p.unlinkIf(ctx, place{folder, filepath.Base(c.target.real), c.target.Info}, func() error {
		if err := c.refs.stillClaimed(); err != nil {
			return err
		}
		return s.commit()
	})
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
// two of them the file is somebody else's too, and so is one that only has a name of
// it: what the row really is, its path did not tell.
func (c *copyPair) ownRow() (own *downloads.Download, err error) {
	for _, d := range c.refs.at[idOf(c.target.Info)] {
		if !finished(d) || (own != nil && own.ID != d.ID) {
			return nil, inUseBy(d.ID)
		}
		own = &d
	}
	for _, name := range c.target.names {
		for _, d := range c.refs.byPath[name] {
			if own == nil || own.ID != d.ID {
				return nil, inUseBy(d.ID)
			}
		}
	}
	return own, nil
}
