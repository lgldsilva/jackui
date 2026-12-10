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
				later := time.Now().Add(time.Second)
				if err := os.WriteFile(src, []byte("new bytes, written mid-run"), 0o644); err != nil {
					t.Error(err)
				}
				_ = os.Chtimes(src, later, later)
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
			if err := Run(context.Background(), ns, root, key, nil); err != nil {
				t.Fatalf("second run: %v", err)
			}
			if got, rerr := readThrough(ns, rel); rerr != nil || string(got) != "new bytes, written mid-run" {
				t.Fatalf("sealed %q, %v; want the new bytes", got, rerr)
			}
		})
	}
}
