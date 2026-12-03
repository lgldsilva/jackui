package handlers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The curtain must fail CLOSED: a hidden local path whose on-disk resolution
// errors (an ancestor that is a regular file, a dangling symlink, or a dead
// FUSE mount) still yields its lexical prefix, so downloads under it stay
// filtered.
func TestDownloadsList_HiddenPrefixSurvivesResolveErrors(t *testing.T) {
	f := newDLHiddenFixture(t)
	if err := os.WriteFile(filepath.Join(f.mount, "blocker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), filepath.Join(f.mount, "dangling")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	cases := map[string]string{
		"blocker/secret":  "5555555555555555555555555555555555555555",
		"dangling/secret": "6666666666666666666666666666666666666666",
	}
	for rel, hash := range cases {
		if err := f.fav.SetLocalPathHidden(context.Background(), f.alice, "Movies", rel, true); err != nil {
			t.Fatalf("SetLocalPathHidden(%s): %v", rel, err)
		}
		f.createDL(t, f.alice, hash, rel, filepath.Join(f.mount, rel, "movie.mkv"))
	}

	got := f.listFor(t, f.alice, false)
	for rel, hash := range cases {
		if containsHash(got, hash) {
			t.Errorf("download under hidden %q leaked while the curtain is closed", rel)
		}
	}
}
