package handlers

import (
	"errors"
	"fmt"
	"os"

	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// errPromoteNotPlaced: what is at the destination of an entry is not its copy, and
// its source cannot be seen.
var errPromoteNotPlaced = errors.New("the source is away, and the destination holds something else")

// ownsDestination reports whether what is at dst was put there by the move of this
// entry. Until its copy is complete, that has another name; the entry records right
// before the copy takes dst (Published), so with the copy still under the other
// name only, what is at dst came from someone else. An error means that it cannot be
// told now: the entry has to stay.
func (pl promotePayload) ownsDestination(src, dst string) (bool, error) {
	if pl.Queued {
		return false, nil
	}
	if !pl.Staged {
		return true, nil // from a version that copied straight into dst
	}
	if !pl.Published {
		return false, nil
	}
	scratch := lh.ScratchOf(src, dst)
	if finished, err := missing(scratch); err != nil || finished {
		return finished, err
	}
	// A file takes its name as a second one, before it loses the first.
	return sameRegularFile(scratch, dst)
}

func sameRegularFile(a, b string) (bool, error) {
	first, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	second, err := os.Lstat(b)
	if err != nil {
		return false, err
	}
	return first.Mode().IsRegular() && os.SameFile(first, second), nil
}

// placed is ownsDestination for an entry whose source is gone. That is also what a
// rename on one disk leaves, which records nothing but keeps the identity.
func (pl promotePayload) placed(src, dst string) (bool, error) {
	if owns, err := pl.ownsDestination(src, dst); owns || err != nil {
		return owns, err
	}
	info, err := os.Lstat(dst)
	if err != nil {
		return false, err
	}
	return pl.SourceID != "" && pl.SourceID == promoteSourceID(info), nil
}

// recordPlacing makes job record when the copy of p takes its destination.
func (o *promoteOpts) recordPlacing(p *promotePlan, job *transfer.Job) {
	job.OnPlace(func() error {
		p.published = true
		if err := o.pending.SetPayload(pendingCtx(), p.pid, o.payload(p, false)); err != nil {
			p.published = false
			return fmt.Errorf("record the copy: %w", err)
		}
		return nil
	})
}
