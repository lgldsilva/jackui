package handlers

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

type purgingRemover struct {
	fakeRemover
	purged []int
}

func (p *purgingRemover) PurgeEncryptedPartial(d downloads.Download) {
	p.purged = append(p.purged, d.ID)
}

// T033: every removal path (delete, batch, stop-seed, promote) funnels through
// notifyRemoved, which purges encrypted partials AFTER the worker drops the row.
func TestNotifyRemovedPurgesEncryptedPartial(t *testing.T) {
	p := &purgingRemover{}
	notifyRemoved(p, &downloads.Download{ID: 7, InfoHash: "h"})
	if len(p.purged) != 1 || p.purged[0] != 7 {
		t.Fatalf("purged = %v", p.purged)
	}
	notifyRemoved(&fakeRemover{}, &downloads.Download{ID: 8}) // no purger: nothing to do
	notifyRemoved(p, nil)
	if len(p.purged) != 1 {
		t.Fatal("nil row purged")
	}
}
