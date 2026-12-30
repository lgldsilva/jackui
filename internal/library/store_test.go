package library

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10)
	s, err := New(pool)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	return s
}

func TestUpsertCreatesAndUpdates(t *testing.T) {
	s := newTestStore(t)

	e, err := s.Upsert(context.Background(), UpsertInput{UserID: 1, InfoHash: "abc123", Magnet: "magnet:?xt=urn:btih:abc123", Name: "Test Movie", PrimaryFile: 0, TotalSize: 1024, Kind: "video"})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if e.ID == 0 {
		t.Fatal("expected positive ID")
	}
	if e.Name != "Test Movie" {
		t.Errorf("name: got %q", e.Name)
	}

	// Re-upsert with new name — should update, not create new row
	e2, err := s.Upsert(context.Background(), UpsertInput{UserID: 1, InfoHash: "abc123", Magnet: "magnet:?xt=urn:btih:abc123", Name: "Renamed", PrimaryFile: 1, TotalSize: 2048, Kind: "video"})
	if err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	if e2.ID != e.ID {
		t.Fatalf("expected same ID (upsert), got %d vs %d", e2.ID, e.ID)
	}
	if e2.Name != "Renamed" || e2.PrimaryFileIndex != 1 {
		t.Errorf("update didn't persist: name=%q file=%d", e2.Name, e2.PrimaryFileIndex)
	}
}

func TestPerUserIsolation(t *testing.T) {
	s := newTestStore(t)
	s.Upsert(context.Background(), UpsertInput{UserID: 1, InfoHash: "ha", Magnet: "magnet:?xt=urn:btih:ha", Name: "A's movie", TotalSize: 0, Kind: "video"})

	s.Upsert(context.Background(), UpsertInput{UserID: 2, InfoHash: "hb", Magnet: "magnet:?xt=urn:btih:hb", Name: "B's movie", TotalSize: 0, Kind: "video"})

	listA, _ := s.List(context.Background(), 1, false, 0)
	if len(listA) != 1 || listA[0].Name != "A's movie" {
		t.Fatalf("user A: expected only own row, got %v", listA)
	}

	listB, _ := s.List(context.Background(), 2, false, 0)
	if len(listB) != 1 || listB[0].Name != "B's movie" {
		t.Fatalf("user B: expected only own row, got %v", listB)
	}

	listAll, _ := s.List(context.Background(), 0, true, 0)
	if len(listAll) != 2 {
		t.Fatalf("admin (includeAll): expected 2, got %d", len(listAll))
	}
}

func TestUpdateResume(t *testing.T) {
	s := newTestStore(t)
	e, _ := s.Upsert(context.Background(), UpsertInput{UserID: 1, InfoHash: "ha", Magnet: "magnet:x", Name: "Movie", Kind: "video"})

	// Fresh entry: last file untracked (-1).
	if e.LastFileIndex != -1 {
		t.Errorf("fresh LastFileIndex: got %d want -1", e.LastFileIndex)
	}

	if err := s.UpdateResume(context.Background(), ResumeInput{ID: e.ID, UserID: 1, Position: 123.5, Duration: 1800, FileIndex: 3}); err != nil {
		t.Fatalf("UpdateResume: %v", err)
	}
	got, _ := s.GetByID(context.Background(), e.ID, 1, false)
	if got.ResumeSeconds != 123.5 {
		t.Errorf("resume: got %v want 123.5", got.ResumeSeconds)
	}
	if got.DurationSeconds != 1800 {
		t.Errorf("duration: got %v want 1800", got.DurationSeconds)
	}
	if got.LastFileIndex != 3 {
		t.Errorf("lastFileIndex: got %d want 3", got.LastFileIndex)
	}

	// Updating with duration=0 should NOT clobber existing duration; fileIndex=-1
	// must leave the tracked file untouched.
	s.UpdateResume(context.Background(), ResumeInput{ID: e.ID, UserID: 1, Position: 200, FileIndex: -1})
	got2, _ := s.GetByID(context.Background(), e.ID, 1, false)
	if got2.DurationSeconds != 1800 {
		t.Errorf("duration overwritten: %v", got2.DurationSeconds)
	}
	if got2.LastFileIndex != 3 {
		t.Errorf("lastFileIndex clobbered by -1: got %d want 3", got2.LastFileIndex)
	}
}

func TestDeleteRefusesOtherUser(t *testing.T) {
	s := newTestStore(t)
	e, _ := s.Upsert(context.Background(), UpsertInput{UserID: 1, InfoHash: "ha", Magnet: "magnet:x", Name: "Movie"})

	// User 2 tries to delete user 1's entry — should fail
	if err := s.Delete(context.Background(), e.ID, 2, false); err == nil {
		t.Fatal("expected error when deleting another user's entry")
	}

	// Admin (includeAll=true) succeeds
	if err := s.Delete(context.Background(), e.ID, 0, true); err != nil {
		t.Fatalf("admin delete: %v", err)
	}
	got, _ := s.GetByID(context.Background(), e.ID, 0, true)
	if got != nil {
		t.Fatal("expected nil after delete")
	}
}

func TestUpsertRequiresHashAndMagnet(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Upsert(context.Background(), UpsertInput{UserID: 1, Magnet: "magnet:x", Name: "X"}); err == nil {
		t.Error("expected error for empty hash")
	}
	if _, err := s.Upsert(context.Background(), UpsertInput{UserID: 1, InfoHash: "h", Name: "X"}); err == nil {
		t.Error("expected error for empty magnet")
	}
}
