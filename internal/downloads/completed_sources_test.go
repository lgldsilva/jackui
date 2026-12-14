package downloads

import (
	"context"
	"slices"
	"testing"
)

// The publication queue asks where the owner's finished copy of one torrent
// file lives: its own row, or the whole-torrent row that carries it.
func TestSourcePaths(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	const hash = "ABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCD"
	add := func(user, index int, path, status string) {
		t.Helper()
		d, err := s.Create(ctx, Download{UserID: user, InfoHash: hash, FileIndex: index, FilePath: path, Name: "n", Magnet: "magnet:?xt=urn:btih:" + hash})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetStatus(ctx, user, d.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	add(1, 3, "/mnt/common/Kept/three.mkv", StatusCompleted)
	add(1, FileIndexWholeTorrent, "/mnt/common/Kept/Pack", StatusCompleted)
	add(1, 4, "/mnt/common/other/four.mkv", StatusCompleted) // another file
	add(1, 5, "", "downloading")                             // not finished: no path yet
	add(1, 6, "/mnt/common/Kept/six.mkv", StatusQueued)      // finished, then re-checked
	add(2, 3, "/mnt/bia/three.mkv", StatusCompleted)         // another owner

	got, err := s.SourcePaths(ctx, 1, "abcdefabcdefabcdefabcdefabcdefabcdefabcd", 3)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if want := []string{"/mnt/common/Kept/Pack", "/mnt/common/Kept/three.mkv"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got, err := s.SourcePaths(ctx, 1, hash, 5); err != nil || len(got) != 1 || got[0] != "/mnt/common/Kept/Pack" {
		t.Fatalf("an unfinished file is still inside the finished pack: %v, %v", got, err)
	}
	// A re-check queues the row again and keeps its path: the file is still
	// there, and still asked about.
	if got, err := s.SourcePaths(ctx, 1, hash, 6); err != nil || !slices.Contains(got, "/mnt/common/Kept/six.mkv") {
		t.Fatalf("a re-checked row lost its source: %v, %v", got, err)
	}
	if got, err := s.SourcePaths(ctx, 3, hash, 3); err != nil || len(got) != 0 {
		t.Fatalf("an account without the torrent: %v, %v", got, err)
	}
}
