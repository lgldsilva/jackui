package renamer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file where a folder should be makes every candidate unreadable: the search
// for a free name must give up, not spin.
func TestResolveTargetConflictReturnsWhenAParentIsAFile(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "Filmes"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- ResolveTargetConflict(base, filepath.Join("Filmes", "movie.mkv")) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still looking for a free name")
	}
}

// A name that cannot be looked at is not a free name (a network mount answering
// EIO over an existing file): the search moves on and still ends.
func TestResolveTargetConflictNeverTakesAnUnreadableName(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	base := t.TempDir()
	closed := filepath.Join(base, "Filmes")
	if err := os.Mkdir(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	target := filepath.Join("Filmes", "movie.mkv")
	got := ResolveTargetConflict(base, target)
	if got == target || got == filepath.Join("Filmes", "movie (2).mkv") {
		t.Errorf("took %q without being able to see it", got)
	}
}
