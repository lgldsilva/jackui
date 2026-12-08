package publicationseed

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/boundedfs"
)

func TestParseSource(t *testing.T) {
	h := strings.Repeat("ab", 20)
	got, idx, err := parseSource("swarm/" + h + "/7")
	if err != nil || got.HexString() != h || idx != 7 {
		t.Fatalf("parse = %s %d %v", got.HexString(), idx, err)
	}
	for _, bad := range []string{"", "torrent/" + h + "/1", "swarm/" + h, "swarm/" + h + "/-1", "swarm/" + h + "/x",
		"swarm/zz/1", "swarm/" + h + "/1/2", "swarm/" + strings.ToUpper(h) + "x/1"} {
		if _, _, err := parseSource(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestSeedFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "movie.mkv"), []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link.mkv")); err != nil {
		t.Fatal(err)
	}
	p, err := seedFile(root, "movie.mkv", 5, os.Lstat)
	if err != nil || p != filepath.Join(root, "movie.mkv") {
		t.Fatalf("seedFile = %q, %v", p, err)
	}
	if p, err := seedFile(root+"/", "movie.mkv", 5, os.Lstat); err != nil || p != filepath.Join(root, "movie.mkv") {
		t.Fatalf("trailing slash: %q, %v", p, err)
	}
	for name, tc := range map[string]struct {
		root, name string
		size       int64
		want       error
	}{
		"empty name":    {root, "", 5, errUnsafeName},
		"dot":           {root, ".", 5, errUnsafeName},
		"dotdot":        {root, "..", 5, errUnsafeName},
		"separator":     {root, "../movie.mkv", 5, errUnsafeName},
		"backslash":     {root, `a\b`, 5, errUnsafeName},
		"nul":           {root, "a\x00b", 5, errUnsafeName},
		"relative root": {"relative", "movie.mkv", 5, errUnsafeName},
		"missing":       {root, "nope.mkv", 5, errMissing},
		"directory":     {root, "dir", 5, errMissing},
		"symlink":       {root, "link.mkv", 5, errMissing},
		"size":          {root, "movie.mkv", 6, errSize},
	} {
		if _, err := seedFile(tc.root, tc.name, tc.size, os.Lstat); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err=%v, want %v", name, err, tc.want)
		}
	}
}

// A hung mount answers within the deadline, and a second stat of the same
// path does not start another goroutine while the first still hangs.
// A stat past its deadline reads as an unavailable mount, not a missing file.
func TestCheckFileTimeoutIsAnUnavailableMount(t *testing.T) {
	if err := checkFile("/x", 1, func(string) (os.FileInfo, error) { return nil, boundedfs.ErrTimeout }); !errors.Is(err, errMountUnavailable) {
		t.Fatalf("timeout must read as an unavailable mount: %v", err)
	}
}
