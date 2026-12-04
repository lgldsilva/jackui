package handlers

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	hashSecret  = "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
	hashSibling = "b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2b2"
	hashOutside = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
)

// breakFavorites swaps the streamer's favourites for one on a closed pool, so
// every hidden-path read fails (stands in for a DB hiccup).
func breakFavorites(t *testing.T, f *dlHiddenFixture) {
	t.Helper()
	pool := seededPool(t)
	fav, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatalf("NewFavorites: %v", err)
	}
	_ = pool.Close()
	f.s.SetFavorites(fav)
}

// When the hidden-path list can't be read, downloads under ANY mount must be
// held back (fail closed); downloads outside every mount stay visible.
func TestDownloadsList_HiddenPathsReadErrorFailsClosed(t *testing.T) {
	f := newDLHiddenFixture(t)
	if err := f.fav.SetLocalPathHidden(context.Background(), f.alice, "Movies", "secret", true); err != nil {
		t.Fatalf("SetLocalPathHidden: %v", err)
	}
	f.createDL(t, f.alice, hashSecret, "Secret", filepath.Join(f.mount, "secret", "movie.mkv"))
	f.createDL(t, f.alice, hashOutside, "Outside", "/dl/pub.mkv")
	breakFavorites(t, f)

	for name, list := range map[string][]downloads.Download{"user": f.listFor(t, f.alice, false), "admin": f.listAll(t, false)} {
		if containsHash(list, hashSecret) {
			t.Errorf("%s view: hidden download leaked when the hidden list could not be read", name)
		}
		if !containsHash(list, hashOutside) {
			t.Errorf("%s view: download outside every mount was dropped", name)
		}
	}
}

// A stored path the lexical join rejects (absolute form) must still hide what
// the local browser hides (it normalises the same way), not be skipped.
func TestDownloadsList_UnjoinableHiddenPathFailsClosed(t *testing.T) {
	f := newDLHiddenFixture(t)
	if err := f.fav.SetLocalPathHidden(context.Background(), f.alice, "Movies", "/secret", true); err != nil {
		t.Fatalf("SetLocalPathHidden: %v", err)
	}
	f.createDL(t, f.alice, hashSecret, "Secret", filepath.Join(f.mount, "secret", "movie.mkv"))
	f.createDL(t, f.alice, hashSibling, "Sibling", filepath.Join(f.mount, "public", "movie.mkv"))

	got := f.listFor(t, f.alice, false)
	if containsHash(got, hashSecret) {
		t.Errorf("download under hidden %q leaked", "/secret")
	}
	if !containsHash(got, hashSibling) {
		t.Errorf("sibling download on the same mount was over-blocked")
	}
}

// Non-admin list: a failed owner lookup on a UserSubpath mount hides the
// mount for the request.
func TestDownloadsList_OwnerLookupFailureFailsClosedForUser(t *testing.T) {
	f := newDLHiddenFixture(t)
	if err := f.fav.SetLocalPathHidden(context.Background(), f.bob, "Home", "private", true); err != nil {
		t.Fatalf("SetLocalPathHidden: %v", err)
	}
	f.createDL(t, f.bob, hashSecret, "BobPrivate", filepath.Join(f.perUser, "bob", "private", "movie.mkv"))
	f.authSt = brokenAuthStore(t)

	if containsHash(f.listFor(t, f.bob, false), hashSecret) {
		t.Errorf("bob's hidden UserSubpath download leaked after the owner lookup failed")
	}
}

// A failed owner lookup must not over-block a non-UserSubpath mount (the exact
// prefix still applies there), while the admin view intentionally over-blocks
// the whole UserSubpath mount.
func TestDownloadsListAll_OwnerLookupFailureScope(t *testing.T) {
	f := newDLHiddenFixture(t)
	ctx := context.Background()
	if err := f.fav.SetLocalPathHidden(ctx, f.bob, "Movies", "secret", true); err != nil {
		t.Fatalf("SetLocalPathHidden Movies: %v", err)
	}
	if err := f.fav.SetLocalPathHidden(ctx, f.bob, "Home", "private", true); err != nil {
		t.Fatalf("SetLocalPathHidden Home: %v", err)
	}
	f.createDL(t, f.bob, hashSecret, "Secret", filepath.Join(f.mount, "secret", "movie.mkv"))
	f.createDL(t, f.alice, hashSibling, "Sibling", filepath.Join(f.mount, "public", "movie.mkv"))
	f.createDL(t, f.alice, hashOutside, "AliceHome", filepath.Join(f.perUser, "alice", "public", "movie.mkv"))
	f.authSt = brokenAuthStore(t)

	got := f.listAll(t, false)
	if containsHash(got, hashSecret) {
		t.Errorf("bob's hidden Movies download leaked")
	}
	if !containsHash(got, hashSibling) {
		t.Errorf("non-UserSubpath sibling was over-blocked by the owner-lookup failure")
	}
	if containsHash(got, hashOutside) {
		t.Errorf("admin view should over-block the whole UserSubpath mount while the owner is unknown")
	}
}

// The fail-closed set must include restricted mounts (AllowedUsers), which the
// public mount listing omits.
func TestDownloadsList_HiddenPathsReadErrorCoversRestrictedMounts(t *testing.T) {
	f := newDLHiddenFixture(t)
	vault := t.TempDir()
	f.browser.SetMounts(append(f.browser.Config(), config.ExternalMount{Name: "Vault", Path: vault, AllowedUsers: []string{"alice"}}))
	if err := f.fav.SetLocalPathHidden(context.Background(), f.alice, "Vault", "secret", true); err != nil {
		t.Fatalf("SetLocalPathHidden: %v", err)
	}
	f.createDL(t, f.alice, hashSecret, "VaultSecret", filepath.Join(vault, "secret", "movie.mkv"))
	breakFavorites(t, f)

	if containsHash(f.listFor(t, f.alice, false), hashSecret) {
		t.Errorf("hidden download on a restricted mount leaked when the hidden list could not be read")
	}
}

// A stored path that normalises to the mount root is ignored by the local
// browser; it must not hide the whole (shared) mount from the downloads lists.
func TestDownloadsListAll_RootLikeHiddenPathIgnored(t *testing.T) {
	for _, p := range []string{"/", ".", "./", "..", "/.."} {
		t.Run(p, func(t *testing.T) {
			f := newDLHiddenFixture(t)
			if err := f.fav.SetLocalPathHidden(context.Background(), f.bob, "Movies", p, true); err != nil {
				t.Fatalf("SetLocalPathHidden: %v", err)
			}
			f.createDL(t, f.alice, hashSibling, "AliceMovie", filepath.Join(f.mount, "public", "movie.mkv"))
			f.createDL(t, f.bob, hashOutside, "BobMovie", filepath.Join(f.mount, "bob-stuff", "movie.mkv"))

			got := f.listAll(t, false)
			if !containsHash(got, hashSibling) {
				t.Errorf("hidden path %q hid alice's download on the shared mount", p)
			}
			if !containsHash(got, hashOutside) {
				t.Errorf("hidden path %q hid bob's own non-hidden download", p)
			}
		})
	}
}
