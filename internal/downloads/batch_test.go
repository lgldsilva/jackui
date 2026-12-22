package downloads

import (
	"context"
	"testing"
)

// batchOf is one request for several files of the torrent of the first row.
func batchOf(rows ...Download) AddParams {
	d := rows[0]
	p := AddParams{UserID: d.UserID, InfoHash: d.InfoHash, Magnet: d.Magnet, Name: d.Name,
		Tracker: d.Tracker, Category: d.Category, Source: d.Source}
	for _, r := range rows {
		p.Files = append(p.Files, AddFile{Index: r.FileIndex, Path: r.FilePath, Size: r.FileSize})
	}
	return p
}

// Add inserts every file of one torrent in a single transaction and
// reports created vs requeued. A fresh batch is all-created.
func TestAddBatch_AllNew(t *testing.T) {
	s := newTestStore(t)
	rows := []Download{
		{UserID: 1, InfoHash: "abc", FileIndex: 0, FilePath: "S01/E01.mkv", FileSize: 100, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
		{UserID: 1, InfoHash: "abc", FileIndex: 1, FilePath: "S01/E02.mkv", FileSize: 200, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
		{UserID: 1, InfoHash: "abc", FileIndex: 2, FilePath: "S01/E03.mkv", FileSize: 300, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
	}
	res, err := s.Add(context.Background(), batchOf(rows...))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if len(res.Rows) != 3 || res.Created != 3 || res.Requeued != 0 {
		t.Fatalf("got rows=%d created=%d requeued=%d, want 3/3/0", len(res.Rows), res.Created, res.Requeued)
	}
	// Rows come back in input order with their per-file fields.
	for i, r := range res.Rows {
		if r.FileIndex != i {
			t.Fatalf("row[%d].FileIndex = %d, want %d", i, r.FileIndex, i)
		}
		if r.Status != StatusQueued {
			t.Fatalf("row[%d].Status = %q, want queued", i, r.Status)
		}
	}
	// All three live in the DB.
	all, err := s.List(context.Background(), 1)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("List returned %d rows, want 3", len(all))
	}
}

// A batch is as idempotent as Create: an already-present file isn't
// duplicated and is counted as requeued, not created.
func TestAddBatch_Idempotent(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Create(context.Background(), Download{UserID: 1, InfoHash: "abc", FileIndex: 0, FilePath: "E01.mkv", FileSize: 100, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"}); err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	res, err := s.Add(context.Background(), batchOf([]Download{
		{UserID: 1, InfoHash: "abc", FileIndex: 0, FilePath: "E01.mkv", FileSize: 100, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
		{UserID: 1, InfoHash: "abc", FileIndex: 1, FilePath: "E02.mkv", FileSize: 200, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
	}...))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if res.Created != 1 || res.Requeued != 1 {
		t.Fatalf("created=%d requeued=%d, want 1/1", res.Created, res.Requeued)
	}
	all, _ := s.List(context.Background(), 1)
	if len(all) != 2 {
		t.Fatalf("List returned %d rows, want 2 (no dup)", len(all))
	}
}

// A paused/failed file in the batch is sent back to the queue (re-queue path of
// the re-add).
func TestAddBatch_RequeuesPaused(t *testing.T) {
	s := newTestStore(t)
	seed, err := s.Create(context.Background(), Download{UserID: 1, InfoHash: "abc", FileIndex: 0, FilePath: "E01.mkv", FileSize: 100, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"})
	if err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	if err := s.SetStatus(context.Background(), 1, seed.ID, StatusPaused); err != nil {
		t.Fatalf("SetStatus paused: %v", err)
	}
	res, err := s.Add(context.Background(), batchOf([]Download{
		{UserID: 1, InfoHash: "abc", FileIndex: 0, FilePath: "E01.mkv", FileSize: 100, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
	}...))
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if res.Created != 0 || res.Requeued != 1 {
		t.Fatalf("created=%d requeued=%d, want 0/1", res.Created, res.Requeued)
	}
	got, _ := s.Get(context.Background(), 1, seed.ID)
	if got.Status != StatusQueued {
		t.Fatalf("paused row not re-queued: status=%q", got.Status)
	}
}

// A malformed row aborts the WHOLE transaction (all-or-nothing): nothing the
// batch would have inserted survives.
func TestAddBatch_AtomicRollback(t *testing.T) {
	s := newTestStore(t)
	res, err := s.Add(context.Background(), batchOf([]Download{
		{UserID: 1, InfoHash: "abc", FileIndex: 0, FilePath: "E01.mkv", FileSize: 100, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
		// PostgreSQL refuses the NUL byte, after the first row is in.
		{UserID: 1, InfoHash: "abc", FileIndex: 1, FilePath: "E02\x00.mkv", FileSize: 200, Name: "Show", Magnet: "magnet:?xt=urn:btih:abc"},
	}...))
	if err == nil {
		t.Fatalf("expected error, got res=%+v", res)
	}
	all, _ := s.List(context.Background(), 1)
	if len(all) != 0 {
		t.Fatalf("rollback failed: %d rows persisted, want 0", len(all))
	}
}

func TestAddBatch_Empty(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Add(context.Background(), AddParams{InfoHash: "abc", Magnet: "m"}); err == nil {
		t.Fatal("expected error for empty batch")
	}
}
