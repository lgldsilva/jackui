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

func TestBrowserListCacheOverlappingMounts(t *testing.T) {
	root := t.TempDir()
	movies := filepath.Join(root, "movies")
	if err := os.Mkdir(movies, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movies, "a.mkv"), []byte("a"), 0644); err != nil {
		t.Fatal(err)
	}
	b := NewBrowser([]config.ExternalMount{{Name: "all", Path: root}, {Name: "movies", Path: movies}})
	a, err := b.List("all", "movies")
	if err != nil || len(a) != 1 || a[0].Path != "movies/a.mkv" {
		t.Fatalf("all: %v %v", a, err)
	}
	a, err = b.List("movies", "")
	if err != nil || len(a) != 1 || a[0].Path != "a.mkv" {
		t.Fatalf("movies: %v %v", a, err)
	}
	if err := os.Remove(filepath.Join(movies, "a.mkv")); err != nil {
		t.Fatal(err)
	}
	b.InvalidatePath(filepath.Join(movies, "a.mkv"))
	for _, m := range []struct{ name, path string }{{"all", "movies"}, {"movies", ""}} {
		a, err = b.List(m.name, m.path)
		if err != nil || len(a) != 0 {
			t.Fatalf("%s: %v %v", m.name, a, err)
		}
	}
}

func TestDirListCacheInvalidationRejectsStaleScansAndAncestors(t *testing.T) {
	c := newDirListCache(time.Minute, 20)
	root := t.TempDir()
	dir := filepath.Join(root, "a", "b")
	file := filepath.Join(dir, "file")
	_, _, generation := c.get("scan")
	c.set("ancestor", root, []Entry{{Name: "old"}}, generation)
	c.set("parent", dir, []Entry{{Name: "old"}}, generation)
	c.invalidatePath(file)
	c.set("scan", dir, []Entry{{Name: "stale"}}, generation)
	for _, key := range []string{"ancestor", "parent", "scan"} {
		if _, ok, _ := c.get(key); ok {
			t.Fatalf("%s survived invalidation", key)
		}
	}
}

func TestDirCacheEvictionExpiryAndClear(t *testing.T) {
	c := newDirListCache(time.Minute, 2)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.set("a", "/a", []Entry{{Name: "a"}}, 0)
	now = now.Add(time.Second)
	c.set("b", "/b", []Entry{{Name: "b"}}, 0)
	now = now.Add(time.Second)
	c.set("c", "/c", []Entry{{Name: "c"}}, 0)
	if _, ok, _ := c.get("a"); ok {
		t.Fatal("oldest entry survived eviction")
	}
	if _, ok, _ := c.get("b"); !ok {
		t.Fatal("newer entry was evicted")
	}
	now = now.Add(2 * time.Minute)
	c.set("d", "/d", []Entry{{Name: "d"}}, 0)
	if _, ok, _ := c.get("b"); ok {
		t.Fatal("expired entry survived eviction")
	}
	if _, ok, _ := c.get("d"); !ok {
		t.Fatal("new entry missing")
	}
	c.clear()
	if _, ok, _ := c.get("d"); ok {
		t.Fatal("entry survived clear")
	}
}
