package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// A limit stored or changed while the torrent runs reaches it at once, and a
// store with rows of an unusable hash does not break the wiring.
func TestWireTorrentLimits(t *testing.T) {
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1)
	store, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	h, closeTorrent := s.SeedActiveForTesting("limits", time.Now())
	defer closeTorrent()
	wireTorrentLimits(s, store)
	for _, want := range []int64{1000, 2000, 0} {
		for _, hash := range []string{h.HexString(), "not-a-hash"} {
			if _, err := store.Add(t.Context(), downloads.AddParams{UserID: 1, InfoHash: hash, Magnet: "magnet:x",
				Files: downloads.WholeTorrent(), DownLimit: &want}); err != nil {
				t.Fatal(err)
			}
		}
		if down, _ := s.TorrentLimitsForTesting(h); down != want {
			t.Errorf("limit in force = %d, want %d", down, want)
		}
	}
}

type fakeArchive struct{ in publicationintent.Intent }

func (f fakeArchive) Archive(context.Context, int64, string) (publicationintent.Intent, error) {
	return f.in, nil
}
func (f fakeArchive) Unarchive(context.Context, int64, string) (publicationintent.Intent, error) {
	return f.in, nil
}

// Another owner without a limit lifts everybody's: the limit is back once that
// owner's publication is archived, or their account deleted.
func TestLimitsFollowOwnersWhoLeaveOtherwise(t *testing.T) {
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1, 2)
	store, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	users, err := auth.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	s := streamer.NewForTesting()
	h, closeTorrent := s.SeedActiveForTesting("owners", time.Now())
	defer closeTorrent()
	wireTorrentLimits(s, store)
	var free *downloads.Download
	for user, limit := range map[int]*int64{1: new(int64(1000)), 2: nil} {
		res, err := store.Add(t.Context(), downloads.AddParams{UserID: user, InfoHash: h.HexString(), Magnet: "magnet:x",
			Files: downloads.WholeTorrent(), DownLimit: limit})
		if err != nil {
			t.Fatal(err)
		}
		if user == 2 {
			free = res.Rows[0]
		}
	}
	want := func(when string, down int64) {
		t.Helper()
		if got, _ := s.TorrentLimitsForTesting(h); got != down {
			t.Errorf("%s: limit = %d, want %d", when, got, down)
		}
	}
	setArchived := func(value string) {
		t.Helper()
		if _, err := pool.ExecContext(t.Context(), `UPDATE downloads SET archived_at=`+value+` WHERE id=$1`, free.ID); err != nil {
			t.Fatal(err)
		}
	}
	want("both", 0)
	seed := int64(free.ID)
	archive := limitsArchive{fakeArchive{publicationintent.Intent{SeedDownloadID: &seed}}, store}
	setArchived("now()")
	if _, err := archive.Archive(t.Context(), 2, "x"); err != nil {
		t.Fatal(err)
	}
	want("publication archived", 1000)
	setArchived("NULL")
	if _, err := archive.Unarchive(t.Context(), 2, "x"); err != nil {
		t.Fatal(err)
	}
	want("publication back", 0)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.DELETE("/users/:id", handlers.DeleteUser(users, s.ApplyAllTorrentLimits))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/users/2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	want("account deleted", 1000)
}
