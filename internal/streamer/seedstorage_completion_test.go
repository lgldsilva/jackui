package streamer

import (
	"os"
	"path/filepath"
	"testing"

	g "github.com/anacrolix/generics"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"
)

// afterKill opens a copy of the live database: what a killed process leaves behind.
func afterKill(t *testing.T, dir string) storage.PieceCompletion {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, ".torrent.bolt.db"))
	if err != nil || len(files) != 1 {
		t.Fatalf("live database: %v, %v", files, err)
	}
	b, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	copied := t.TempDir()
	if err := os.WriteFile(filepath.Join(copied, filepath.Base(files[0])), b, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := storage.NewBoltPieceCompletion(copied)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// Regression: since anacrolix 1.66 a verdict waits in memory for a Checkpoint
// nobody asked for, so a killed process forgot every piece it had read from Drive.
func TestLayoutCompletion_VerdictSurvivesAKill(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.NewBoltPieceCompletion(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	info := &metainfo.Info{Name: "Pack", PieceLength: 16, Pieces: make([]byte, 3*20), Files: []metainfo.FileInfo{
		{Path: []string{"a"}, Length: 24}, {Path: []string{"b"}, Length: 24},
	}}
	relocated := newFileIndexSet()
	relocated.add(0)
	c := newLayoutCompletion(info, relocated, db)
	key := func(i int) metainfo.PieceKey { return metainfo.PieceKey{InfoHash: metainfo.Hash{1}, Index: i} }
	for i := range 3 {
		if err := c.Set(key(i), g.Some(true)); err != nil {
			t.Fatal(err)
		}
	}
	saved := afterKill(t, dir)
	for i, want := range []bool{true, false, false} { // relocated, border, free
		if got, err := saved.Get(key(i)); err != nil || got.Complete != want {
			t.Errorf("piece %d after a kill: %+v, %v; want complete=%v", i, got, err, want)
		}
	}
	if err := c.Set(key(0), g.Some(false)); err != nil {
		t.Fatal(err)
	}
	if got, _ := afterKill(t, dir).Get(key(0)); got.Complete {
		t.Error("a piece that failed its check is still saved as complete")
	}
}

// A file on a Drive mount is only read: no fsync for each piece it proves.
func TestLayoutCompletion_AsksForNoFileSync(t *testing.T) {
	var c storage.PieceCompletion = layoutCompletion{}
	if p, ok := c.(storage.PieceCompletionPersistenter); !ok || p.Persistent() {
		t.Error("anacrolix would fsync every relocated file, piece by piece")
	}
	if _, ok := c.(storage.PieceCompletionCheckpointer); ok {
		t.Error("anacrolix would fsync the files before each checkpoint")
	}
}

// A store that keeps nothing between runs has no Checkpoint to call.
func TestLayoutCompletion_WorksWithoutCheckpoint(t *testing.T) {
	c := layoutCompletion{durable: storage.NewMapPieceCompletion(), session: storage.NewMapPieceCompletion(), settled: []bool{true}}
	k := metainfo.PieceKey{}
	if err := c.Set(k, g.Some(true)); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(k); err != nil || !got.Complete {
		t.Errorf("verdict = %+v, %v", got, err)
	}
}

func BenchmarkLayoutCompletion_Set(b *testing.B) {
	db, err := storage.NewBoltPieceCompletion(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	c := layoutCompletion{durable: db, session: storage.NewMapPieceCompletion(), settled: make([]bool, b.N)}
	for i := range c.settled {
		c.settled[i] = true
	}
	b.ResetTimer()
	for i := range b.N {
		if err := c.Set(metainfo.PieceKey{Index: i}, g.Some(true)); err != nil {
			b.Fatal(err)
		}
	}
}
