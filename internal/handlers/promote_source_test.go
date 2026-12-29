package handlers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func promotionStore(t *testing.T, path string, linked int) *downloads.Store {
	t.Helper()
	db := dbtest.NewFailRowsDB(t, [][]any{{7, 1, "hash", 0, path, 7, "movie.mkv", "m", "", "", "completed", 7,
		nil, nil, "", time.Now(), "normal", 0, nil, "", "", "", "", "", linked, nil, false, nil, false}}, nil)
	store, err := downloads.New(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func TestPromotionSourceChanged(t *testing.T) {
	for _, change := range []string{"row", "file", "linked"} {
		t.Run(change, func(t *testing.T) {
			p := failingPlan(t)
			p.dst = filepath.Join(t.TempDir(), "movie.mkv")
			p.d.FilePath, p.d.Status, p.d.UserID = p.src, downloads.StatusCompleted, 1
			path := p.src
			switch change {
			case "row":
				path += ".new"
			case "file":
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("another"), 0600); err != nil {
					t.Fatal(err)
				}
			case "linked":
				p.d.Linked = true
			}
			o := &promoteOpts{store: promotionStore(t, path, 0), userID: 1}
			err := runPromotePlan(o, p, nil)
			if err == nil || change != "linked" && !errors.Is(err, errPromoteStale) {
				t.Errorf("unexpected result: %v", err)
			}
			if _, err := os.Stat(p.src); err != nil {
				t.Error("source moved")
			}
			if _, err := os.Stat(p.dst); !os.IsNotExist(err) {
				t.Error("destination written")
			}
		})
	}
}

func TestPromotionRejectsLinkedAtAdmission(t *testing.T) {
	p := failingPlan(t)
	o := &promoteOpts{store: promotionStore(t, p.src, 1), userID: 1, id: 7, sharedDir: t.TempDir()}
	plan, err := promotePreparePlan(o)
	if plan != nil || err == nil || err.Error() != "linked files cannot be promoted" {
		t.Fatalf("plan = %v, err = %v", plan != nil, err)
	}
}

func TestPromotionResumeAfterReplacement(t *testing.T) {
	p := failingPlan(t)
	o := &promoteOpts{userID: 1}
	pt := transfer.Pending{Src: p.src, Dst: filepath.Join(t.TempDir(), "movie.mkv"), Payload: o.payload(p, true)}
	if err := os.Rename(p.src, p.src+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.src, []byte("another"), 0600); err != nil {
		t.Fatal(err)
	}
	tr := transfer.New()
	r := TransferResume{Downloads: promotionStore(t, pt.Src, 0), Tracker: tr}
	r.reconcilePromote(pt, false)
	waitTrackerIdle(t, tr)
	if b, err := os.ReadFile(pt.Src); err != nil || string(b) != "another" {
		t.Fatalf("resumed move took a different source: %q, %v", b, err)
	}
}
