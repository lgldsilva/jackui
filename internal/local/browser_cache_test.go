package local

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

func TestBrowserListCacheHitAndInvalidation(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := NewBrowser([]config.ExternalMount{{Name: "media", Path: root}})
	now := time.Now()
	b.listCache.now = func() time.Time { return now }

	first, err := b.List("media", "")
	if err != nil || len(first) != 1 {
		t.Fatalf("first list: len=%d err=%v", len(first), err)
	}

	// Create a new directory on disk without invalidating — cache serves stale snapshot within TTL.
	beta := filepath.Join(root, "beta")
	if err := os.Mkdir(beta, 0o755); err != nil {
		t.Fatal(err)
	}
	second, err := b.List("media", "")
	if err != nil || len(second) != 1 {
		t.Fatalf("expected cached len=1, got len=%d err=%v", len(second), err)
	}

	// InvalidatePath on child invalidates parent listing immediately.
	b.InvalidatePath(beta)
	third, err := b.List("media", "")
	if err != nil || len(third) != 2 {
		t.Fatalf("expected fresh len=2 after InvalidatePath, got len=%d err=%v", len(third), err)
	}

	// TTL expiry also refreshes automatically.
	gamma := filepath.Join(root, "gamma")
	if err := os.Mkdir(gamma, 0o755); err != nil {
		t.Fatal(err)
	}
	now = now.Add(listCacheTTL + time.Second)
	fourth, err := b.List("media", "")
	if err != nil || len(fourth) != 3 {
		t.Fatalf("expected fresh len=3 after TTL, got len=%d err=%v", len(fourth), err)
	}
}

func TestBrowserListConcurrentSubdirs(t *testing.T) {
	root := t.TempDir()
	for i := range 20 {
		dir := filepath.Join(root, fmt.Sprintf("dir-%02d", i))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "video.mkv"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b := NewBrowser([]config.ExternalMount{{Name: "media", Path: root}})
	entries, err := b.List("media", "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 20 {
		t.Fatalf("len = %d, want 20", len(entries))
	}
	for i, e := range entries {
		want := fmt.Sprintf("dir-%02d", i)
		if e.Name != want || e.ChildCount != 1 {
			t.Fatalf("entry[%d] = (%q, children=%d), want (%q, 1)", i, e.Name, e.ChildCount, want)
		}
	}
}
