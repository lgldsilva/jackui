package encmigrate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A write to a source after it was hashed must survive the run, for a file at
// the mount root as well as one inside a directory adopted in place, and the
// next run must seal the new bytes.
func TestSourceRewrittenAfterVerifyIsKept(t *testing.T) {
	for _, rel := range []string{"root.txt", "Docs/nested.txt"} {
		t.Run(rel, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "Media")
			write(t, root, rel, []byte("old bytes"))
			src := filepath.Join(root, filepath.FromSlash(rel))
			key := testKey()
			restore := installFaults(func(point string) {
				if point != "container.verified" {
					return
				}
				if err := os.WriteFile(src, []byte("new bytes, written mid-run"), 0o644); err != nil {
					t.Error(err)
				}
			})
			err := Run(context.Background(), mustNS(t, root, key), root, key, nil)
			restore()
			if err == nil || !strings.Contains(err.Error(), "source changed") {
				t.Fatalf("run = %v, want a source-changed conflict", err)
			}
			if got, rerr := os.ReadFile(src); rerr != nil || string(got) != "new bytes, written mid-run" {
				t.Fatalf("the newer source was lost: %q, %v", got, rerr)
			}
			ns := mustNS(t, root, key)
			// Nothing stale was published: the name still serves the new bytes.
			if got, rerr := readThrough(ns, rel); rerr != nil || string(got) != "new bytes, written mid-run" {
				t.Fatalf("between runs %q is served as %q, %v", rel, got, rerr)
			}
			if err := Run(context.Background(), ns, root, key, nil); err != nil {
				t.Fatalf("second run: %v", err)
			}
			if got, rerr := readThrough(ns, rel); rerr != nil || string(got) != "new bytes, written mid-run" {
				t.Fatalf("sealed %q, %v; want the new bytes", got, rerr)
			}
		})
	}
}

// A staging file that is only being read (verification) keeps a fresh mtime,
// so another run never takes it for an abandoned one.
func TestKeepFreshBumpsTheStagingMtime(t *testing.T) {
	prev := stagingGrace
	stagingGrace = 40 * time.Millisecond
	t.Cleanup(func() { stagingGrace = prev })
	path := filepath.Join(t.TempDir(), stagingFile)
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	stop := keepFresh(path)
	time.Sleep(60 * time.Millisecond)
	stop()
	st, err := os.Stat(path)
	if err != nil || !st.ModTime().After(old.Add(30*time.Minute)) {
		t.Fatalf("mtime not refreshed: %v, %v", st.ModTime(), err)
	}
	stagingGrace = 0
	keepFresh(path)() // disabled grace: a no-op stop
}
