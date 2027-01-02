package handlers

import (
	"fmt"

	lh "github.com/lgldsilva/jackui/internal/handlers/local"
	"github.com/lgldsilva/jackui/internal/transfer"
)

// ownsDestination reports whether what is at dst was put there by the move of this
// entry. Until its copy is complete, that has another name; the entry records right
// before the copy takes dst (Published), so with the copy still under the other
// name too, what is at dst came from someone else.
func (pl promotePayload) ownsDestination(src, dst string) bool {
	if pl.Queued {
		return false
	}
	if !pl.Staged {
		return true // from a version that copied straight into dst
	}
	finished, err := missing(lh.ScratchOf(src, dst))
	return pl.Published && err == nil && finished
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
