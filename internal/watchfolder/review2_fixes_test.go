package watchfolder

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

// With the real DestinationService: a base that is not one of the owner's
// destinations fails destination_invalid; it never falls back to the
// default download dir.
func TestBadLocalBaseNeverFallsBackToDefault(t *testing.T) {
	dests := &handlers.DestinationService{Mounts: []config.ExternalMount{{Name: "Media", Path: "/media"}},
		ResolveUser: func(int) string { return "u" }}
	e := newEnv(t, func(c *Config) {
		c.Resolve = dests.Resolve
		c.Aliases["homelab"] = Alias{Name: "homelab", Kind: config.WatchKindLocal, Base: "/elsewhere", Subdir: "Incoming"}
		c.Aliases["empty"] = Alias{Name: "empty", Kind: config.WatchKindLocal}
	})
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("homelab/a.torrent", doc)
	e.drop("empty/b.torrent", doc)
	e.settle()
	e.settle()
	if len(e.rows()) != 0 || !e.exists("_failed/a.torrent") || !e.exists("_failed/b.torrent") {
		t.Fatalf("bad bases must fail, rows=%+v", e.rows())
	}
	e.w.cfg.Aliases["homelab"] = Alias{Name: "homelab", Kind: config.WatchKindLocal, Base: "/media", Subdir: "Incoming"}
	e.drop("homelab/c.torrent", doc)
	e.settle()
	if rows := e.rows(); len(rows) != 1 || rows[0].DestBase != "/media" || rows[0].DestSubdir != "Incoming" {
		t.Fatalf("a good base resolves: %+v", rows)
	}
}

// Permanent publication errors are refusals, and a Drive item that keeps
// hitting transient errors gives up after maxDriveAttempts.
func TestDrivePermanentAndExhaustedErrors(t *testing.T) {
	for _, err := range []error{publicationintent.ErrInvalid, publicationintent.ErrNotFound, publicationintent.ErrNodeMismatch, publicationrequest.ErrUserFolder} {
		if r, ok := driveReason(err); !ok || r != ReasonDriveRefused {
			t.Fatalf("%v must be a refusal", err)
		}
	}
	e := newEnv(t)
	calls := 0
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		calls++
		return publicationrequest.BatchProgress{}, errBoom
	}
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/a.torrent", doc)
	for range maxDriveAttempts + 3 {
		e.w.Scan(context.Background())
	}
	if calls != maxDriveAttempts || !e.exists("_failed/a.torrent") {
		t.Fatalf("calls %d; must give up after %d attempts", calls, maxDriveAttempts)
	}
}

// A claimed item whose destination changed (alias edited across a
// restart) is re-keyed, not stuck.
func TestClaimedItemFollowsADestinationChange(t *testing.T) {
	e := newEnv(t)
	e.rec.saveErr = nil
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		return publicationrequest.BatchProgress{}, errBoom // infra: stays claimed
	}
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/a.torrent", doc)
	e.settle()
	if len(e.processing()) != 1 {
		t.Fatal("setup: the item must be claimed and pending")
	}
	a := e.w.cfg.Aliases["drive"]
	a.Logical = "other"
	e.w.cfg.Aliases["drive"] = a
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		return publicationrequest.BatchProgress{Total: 2, Done: 2, Created: 2}, nil
	}
	e.w.Scan(context.Background())
	if !e.exists(e.today() + "/a.torrent") {
		t.Fatal("the item must finish on its new destination")
	}
}
