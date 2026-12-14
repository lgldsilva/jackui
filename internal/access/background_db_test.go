package access

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

// The publication queue runs long after the request that fed it: the account
// is judged again, as it is now.
func TestDriveAllowedFollowsTheAccount(t *testing.T) {
	f := newFixture(t)
	s, ctx := f.svc, t.Context()
	ask := func(uid int) bool {
		t.Helper()
		ok, err := s.DriveAllowed(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !ask(f.user) || !ask(f.guest) {
		t.Fatal("an inactive policy judges nobody: the grant check stays alone")
	}
	f.activate(t)
	if !ask(f.user) || !ask(f.admin) {
		t.Fatal("user or admin lost the drive permission by activation alone")
	}
	if ask(f.guest) || ask(f.disabled) || ask(987654) {
		t.Fatal("guest, disabled or deleted account may publish")
	}
	view, err := s.ViewFor(ctx, f.user, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetOverrides(ctx, f.admin, f.user, map[string]bool{Drive: false}, view.Version); err != nil {
		t.Fatal(err)
	}
	if ask(f.user) {
		t.Fatal("the drive permission was taken away and the account still publishes")
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	s.Invalidate()
	if ok, err := s.DriveAllowed(gone, f.user2); ok || err == nil {
		t.Fatalf("no database: got %t, %v; want an error, never an answer", ok, err)
	}
}

// A folder rule may withhold "drive" from part of a mount: a file there is
// not published, whoever owns the download that put it there.
func TestDriveSourceFollowsTheFolderRules(t *testing.T) {
	f := newFolders(t)
	s, ctx := f.svc, t.Context()
	common, private := f.mounts[0].Path, f.mounts[1].Path
	for _, dir := range []string{filepath.Join(common, "Kept"), filepath.Join(common, "Open", "Sub"), filepath.Join(private, "bia")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(uid int, path string) bool {
		t.Helper()
		ok, err := s.DriveSourceAllowed(ctx, uid, path)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	kept, open := filepath.Join(common, "Kept", "film.mkv"), filepath.Join(common, "Open", "Sub", "film.mkv")
	if !ask(f.user, kept) {
		t.Fatal("an inactive policy refused a publication")
	}
	f.activate(t)
	f.request(f.admin, "PUT", "/admin/permissions/resources", fmt.Sprintf(
		`{"userId":%d,"mount":"Common","version":0,"rules":[{"path":"Kept","actions":["drive"],"deny":true}]}`, f.user), 200)

	for path, want := range map[string]bool{
		kept:                                false, // the rule
		open:                                true,
		filepath.Join(common, "Kept"):       false, // a whole-torrent row names the folder
		filepath.Join(private, "ana", "a"):  true,  // the account's own root
		filepath.Join(private, "bia", "a"):  false, // somebody else's
		filepath.Join(t.TempDir(), "a.mkv"): true,  // no mount, no rule can name it
		"":                                  false, // no record of the copy: no folder to judge
	} {
		if got := ask(f.user, path); got != want {
			t.Errorf("%s: got %t, want %t", path, got, want)
		}
	}
	if !ask(f.user2, kept) {
		t.Error("the rule is ana's: bia publishes from the same folder")
	}
	if ask(f.guest, open) {
		t.Error("an account without the drive permission published")
	}
}

func TestAutoDownloadAllowedFollowsTheAccount(t *testing.T) {
	f := newFolders(t)
	s, ctx := f.svc, t.Context()
	ask := func(uid int) bool {
		t.Helper()
		ok, err := s.AutoDownloadAllowed(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !ask(f.user) || !ask(f.guest) {
		t.Fatal("an inactive policy must not stop anything")
	}
	f.activate(t)
	if !ask(f.user) {
		t.Fatal("user with lists and downloads refused")
	}
	if ask(f.guest) || ask(f.disabled) || ask(987654) {
		t.Fatal("guest, disabled or deleted account allowed to queue downloads")
	}
	for uid, missing := range map[int]string{f.user: Downloads, f.user2: Lists} {
		if _, err := s.SetOverrides(ctx, f.admin, uid, map[string]bool{missing: false}, 0); err != nil {
			t.Fatal(err)
		}
		if ask(uid) {
			t.Fatalf("account without %q allowed to queue a watchlist hit", missing)
		}
	}
	gone, cancel := context.WithCancel(ctx)
	cancel()
	s.Invalidate()
	if ok, err := s.AutoDownloadAllowed(gone, f.user2); ok || err == nil {
		t.Fatalf("no database: got %t, %v; want an error, never an answer", ok, err)
	}
}

// A mount that stops answering must not park the publication queue: the
// question comes back unanswered, never as a yes or a no.
func TestDriveSourceDoesNotWaitForAWedgedMount(t *testing.T) {
	f := newFolders(t)
	s, ctx := f.svc, t.Context()
	f.activate(t)
	common, private := f.mounts[0].Path, f.mounts[1].Path
	file := filepath.Join(common, "film.mkv")
	if ok, err := s.DriveSourceAllowed(ctx, f.user, file); !ok || err != nil {
		t.Fatalf("healthy mounts: %t, %v", ok, err)
	}
	wedged := ""
	t.Cleanup(func() { statBounded = boundedfs.Default.Stat })
	statBounded = func(p string) (os.FileInfo, error) {
		if p == wedged {
			return nil, boundedfs.ErrTimeout
		}
		return os.Stat(p)
	}
	// Neither the file's own disk nor another mount on the way to the answer.
	for _, wedged = range []string{file, private} {
		ok, err := s.DriveSourceAllowed(ctx, f.user, file)
		if ok || !errors.Is(err, boundedfs.ErrTimeout) {
			t.Errorf("wedged %s: got %t, %v; want no answer", wedged, ok, err)
		}
	}
	// A wedged mount is noticed at its root: the file inside it is not waited
	// for as well.
	wedged = common
	var asked []string
	inner := statBounded
	statBounded = func(p string) (os.FileInfo, error) {
		asked = append(asked, p)
		return inner(p)
	}
	if ok, err := s.DriveSourceAllowed(ctx, f.user, file); ok || !errors.Is(err, boundedfs.ErrTimeout) || slices.Contains(asked, file) {
		t.Errorf("wedged root: got %t, %v after asking %v; want no answer and the file left alone", ok, err, asked)
	}
	// A path that is merely missing is not a wedged mount.
	wedged = ""
	if ok, err := s.DriveSourceAllowed(ctx, f.user, filepath.Join(common, "gone", "x.mkv")); !ok || err != nil {
		t.Errorf("missing file: %t, %v", ok, err)
	}
}
