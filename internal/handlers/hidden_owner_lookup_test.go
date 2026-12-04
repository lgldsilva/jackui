package handlers

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

// brokenAuthStore returns an auth store whose DB is closed, so every username
// lookup fails (stands in for a DB outage during the request).
func brokenAuthStore(t *testing.T) *auth.Store {
	t.Helper()
	db := dbtest.NewDB(t)
	st, err := auth.New(db)
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	_ = db.Close()
	return st
}

// When the owner's username cannot be resolved (deleted account, DB hiccup),
// a hidden entry on a UserSubpath mount must NOT degrade to the unscoped
// "<mount>/<path>" prefix: the curtain has to fail closed for that mount.
func TestDownloadsListAll_HiddenUserSubpathFailsClosedOnOwnerLookup(t *testing.T) {
	f := newDLHiddenFixture(t)
	ctx := context.Background()
	if err := f.fav.SetLocalPathHidden(ctx, f.bob, "Home", "private", true); err != nil {
		t.Fatalf("SetLocalPathHidden: %v", err)
	}
	const hash = "7777777777777777777777777777777777777777"
	f.createDL(t, f.bob, hash, "BobPrivate", filepath.Join(f.perUser, "bob", "private", "movie.mkv"))
	f.authSt = brokenAuthStore(t)

	if containsHash(f.listAll(t, false), hash) {
		t.Errorf("download under bob's hidden UserSubpath folder leaked after the owner lookup failed")
	}
	if !containsHash(f.listAll(t, true), hash) {
		t.Errorf("revealed view should still list bob's download")
	}
}

// A cancelled request must not break the owner lookup: the curtain resolves
// on a detached context like the rest of the hidden-filter code.
func TestHiddenLocalPrefixes_CancelledRequestStillScopesOwner(t *testing.T) {
	f := newDLHiddenFixture(t)
	if err := f.fav.SetLocalPathHidden(context.Background(), f.bob, "Home", "private", true); err != nil {
		t.Fatalf("SetLocalPathHidden: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	got := hiddenLocalPrefixes(ctx, f.s, f.browser, f.authSt, f.bob, false)
	want := filepath.Join(f.perUser, "bob", "private")
	if !slices.Contains(got, want) {
		t.Errorf("prefixes = %q, want to contain %q", got, want)
	}
}

// The fail-closed fallback can yield a filesystem-root prefix (a UserSubpath
// mount rooted at "/"); descendants must still match.
func TestPathUnder_RootAndSiblingPrefixes(t *testing.T) {
	cases := []struct {
		file, prefix string
		want         bool
	}{
		{"/bob/private/movie.mkv", "/", true},
		{"/a/movies/x.mkv", "/a/movies", true},
		{"/a/movies", "/a/movies", true},
		{"/a/movies-extra/x.mkv", "/a/movies", false},
		{"/a/x.mkv", "", false},
	}
	for _, c := range cases {
		if got := pathUnder(c.file, c.prefix); got != c.want {
			t.Errorf("pathUnder(%q, %q) = %v, want %v", c.file, c.prefix, got, c.want)
		}
	}
}
