package access

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func TestDownloadAllowedRechecksLiveDestinations(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	ctx := t.Context()
	s.DownloadDir = t.TempDir()
	custom := filepath.Join(f.mounts[1].Path, "ana")
	if !s.DownloadAllowed(ctx, f.user, f.mounts[0].Path, "", false) {
		t.Fatal("legacy changed")
	}
	f.activate(t)
	for _, tc := range []struct {
		uid       int
		base, sub string
		arr, want bool
	}{
		{f.user, custom, "my movies", false, true}, {f.user, custom, "../bia", false, false}, {f.user, custom, "secret/Films/alias", false, false},
		{f.user, filepath.Join(s.DownloadDir, "ana", "Movies"), "", false, true}, {f.user, filepath.Join(s.DownloadDir, "bia"), "", false, false},
		{f.user, f.mounts[0].Path, "", false, false}, {f.user, custom, "", true, false}, {f.user2, custom, "", false, false},
		{f.user, "", "", false, true}, {f.guest, "", "", false, false}, {f.disabled, custom, "", false, false},
	} {
		if got := s.DownloadAllowed(ctx, tc.uid, tc.base, tc.sub, tc.arr); got != tc.want {
			t.Errorf("%+v got %t", tc, got)
		}
	}
	if err := os.Symlink(custom, filepath.Join(s.DownloadDir, "ana")); err != nil {
		t.Fatal(err)
	}
	if s.DownloadAllowed(ctx, f.user, filepath.Join(s.DownloadDir, "ana"), "", false) {
		t.Fatal("aliased target")
	}
	s.Browser.SetMounts(f.mounts[:1])
	if s.DownloadAllowed(ctx, f.user, custom, "", false) {
		t.Fatal("removed mount")
	}
}

// The default root stops being private as soon as a configured mount exposes
// it: at, above or below, that mount has an audience and rules of its own.
func TestDownloadAllowedDefaultRootUnderAMount(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	ctx := t.Context()
	parent := t.TempDir()
	s.DownloadDir = filepath.Join(parent, "downloads")
	target := filepath.Join(s.DownloadDir, "ana", "Movies")
	f.activate(t)
	if !s.DownloadAllowed(ctx, f.user, target, "", false) {
		t.Fatal("unexposed default root refused")
	}
	for name, path := range map[string]string{"equal": s.DownloadDir, "ancestor": parent, "descendant": target} {
		s.Browser.SetMounts(append(slices.Clone(f.mounts), config.ExternalMount{Name: "Storage", Path: path}))
		if s.DownloadAllowed(ctx, f.user, target, "", false) {
			t.Errorf("%s mount: default root still treated as private", name)
		}
	}

	// The same folder reached through a link: the names do not overlap, the
	// directories do.
	shared := t.TempDir()
	if err := os.Mkdir(filepath.Join(shared, "dl"), 0700); err != nil {
		t.Fatal(err)
	}
	s.DownloadDir = filepath.Join(parent, "alias")
	if err := os.Symlink(filepath.Join(shared, "dl"), s.DownloadDir); err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(s.DownloadDir, "ana", "Movies")
	s.Browser.SetMounts(slices.Clone(f.mounts))
	if !s.DownloadAllowed(ctx, f.user, target, "", false) {
		t.Fatal("linked default root refused while nothing exposes it")
	}
	s.Browser.SetMounts(append(slices.Clone(f.mounts), config.ExternalMount{Name: "Storage", Path: shared}))
	if s.DownloadAllowed(ctx, f.user, target, "", false) {
		t.Error("default root linked into a mount still treated as private")
	}
}

// Fails closed without the database while active; an inactive policy keeps
// answering from the cached state, so a blip never refuses a download.
func TestDownloadAllowedDatabaseFailure(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	s.DownloadDir = t.TempDir()
	target := filepath.Join(s.DownloadDir, "ana")
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if !s.DownloadAllowed(t.Context(), f.user, target, "", false) || !s.DownloadAllowed(gone, f.user, target, "", false) {
		t.Fatal("inactive policy refused a download")
	}
	f.activate(t)
	if !s.DownloadAllowed(t.Context(), f.user, target, "", false) {
		t.Fatal("active policy refused the private root")
	}
	if s.DownloadAllowed(gone, f.user, target, "", false) {
		t.Fatal("active policy allowed without the database")
	}
}

// A mount configured relative to the working directory overlaps the folders
// inside it like any other.
func TestOverlapsRelativeMount(t *testing.T) {
	t.Chdir(t.TempDir())
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	personal := filepath.Join(wd, "media", "downloads", "ana")
	for _, mount := range []string{"./media", "media/downloads/ana/films", "."} {
		if !overlaps(personal, mount) {
			t.Errorf("mount %q not seen as overlapping %q", mount, personal)
		}
	}
	for _, mount := range []string{"other", "./media2", ""} {
		if mount != "" && overlaps(personal, mount) {
			t.Errorf("mount %q wrongly overlaps %q", mount, personal)
		}
	}
}

// Work resumed without a request is judged by the account as it is now.
func TestTransferAllowedFollowsTheAccount(t *testing.T) {
	f := newFolders(t)
	s, ctx := f.svc, t.Context()
	ask := func(uid int) bool {
		t.Helper()
		ok, err := s.TransferAllowed(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !ask(f.user) || !ask(f.guest) || !ask(f.disabled) {
		t.Fatal("an inactive policy must not stop anything")
	}
	f.activate(t)
	if !ask(f.user) {
		t.Fatal("user with the downloads permission refused")
	}
	if ask(f.guest) || ask(f.disabled) || ask(987654) {
		t.Fatal("guest, disabled or deleted account allowed to promote")
	}
	// The pending entry was left by a downloads route: that is the permission
	// asked again, and files neither stands in for it nor is needed.
	if _, err := s.SetOverrides(ctx, f.admin, f.user2, map[string]bool{Downloads: false}, 0); err != nil {
		t.Fatal(err)
	}
	if ask(f.user2) {
		t.Fatal("account without the downloads permission allowed to resume a promote")
	}
	if _, err := s.SetOverrides(ctx, f.admin, f.user2, map[string]bool{Files: false}, 1); err != nil {
		t.Fatal(err)
	}
	if !ask(f.user2) {
		t.Fatal("account that may still promote refused for lacking the files permission")
	}
	// A folder rule scopes the account to mount entries; a promotion names
	// paths on disk, so it is refused like the promote routes refuse it.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO resource_permissions(owner_id,user_id,mount,mount_key,path,actions,deny)
		VALUES(0,$1,'Common',repeat('a',64),'',ARRAY['list'],false)`, f.user); err != nil {
		t.Fatal(err)
	}
	if ask(f.user) {
		t.Fatal("account scoped by a folder rule allowed to promote")
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	s.Invalidate()
	if ok, err := s.TransferAllowed(gone, f.user2); ok || err == nil {
		t.Fatalf("no database: got %t, %v; want an error, never an answer", ok, err)
	}
}

// A request still being served is told when the policy could not answer; the
// worker, which tries again by itself, keeps reading that as "not now".
func TestDestinationAllowedTellsUnknownFromRefused(t *testing.T) {
	f := newFolders(t)
	s, ctx := f.svc, t.Context()
	f.activate(t)
	if ok, err := s.DestinationAllowed(ctx, f.user, "", ""); !ok || err != nil {
		t.Fatalf("default folder of a user: %t, %v", ok, err)
	}
	if ok, err := s.DestinationAllowed(ctx, f.guest, "", ""); ok || err != nil {
		t.Fatalf("guest: got %t, %v; want a plain refusal", ok, err)
	}
	if ok, err := s.DestinationAllowed(ctx, 987654, "", ""); ok || err != nil {
		t.Fatalf("deleted account: got %t, %v; want a plain refusal", ok, err)
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	s.Invalidate()
	if ok, err := s.DestinationAllowed(gone, f.user, "", ""); ok || err == nil {
		t.Fatalf("no database: got %t, %v; want an error, never an answer", ok, err)
	}
	if s.DownloadAllowed(gone, f.user, "", "", false) {
		t.Fatal("the worker was let through without an answer")
	}
}
