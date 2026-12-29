package downloads

import (
	"context"
	"slices"
	"testing"
)

// OwnerRowsAfter must page one owner's whole row set in bounded keyset reads
// (the file manager source), never another owner's rows, never a duplicate.
func TestOwnerRowsAfterPagesEveryRowOfOneOwner(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	const hash = "ABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCD"
	for i := range 5 {
		d, err := s.Create(ctx, Download{UserID: 1, InfoHash: hash, FileIndex: i,
			FilePath: "p/" + string(rune('a'+i)), Name: string(rune('a'+i)) + ".mkv", Magnet: "magnet:?xt=urn:btih:" + hash})
		if err != nil {
			t.Fatal(err)
		}
		_ = d
	}
	if _, err := s.Create(ctx, Download{UserID: 2, InfoHash: hash, FileIndex: 0,
		FilePath: "p/other", Name: "other.mkv", Magnet: "magnet:?xt=urn:btih:" + hash}); err != nil {
		t.Fatal(err)
	}

	var ids []int
	var after int64
	pages := 0
	for {
		page, err := s.OwnerRowsAfter(ctx, 1, after, 2)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, d := range page {
			ids = append(ids, d.ID)
			after = int64(d.ID)
			if d.UserID != 1 {
				t.Fatalf("paged another owner's row: %+v", d)
			}
		}
		if len(page) < 2 {
			break
		}
	}
	if pages != 3 || len(ids) != 5 {
		t.Fatalf("pages=%d ids=%v, want 3 pages covering 5 rows", pages, ids)
	}
	if !slices.IsSorted(ids) {
		t.Fatalf("keyset order must be ascending ids, got %v", ids)
	}
	if got, err := s.OwnerRowsAfter(ctx, 99, 0, 10); err != nil || len(got) != 0 {
		t.Fatalf("unknown owner: rows=%d err=%v", len(got), err)
	}
	if got, err := s.OwnerRowsAfter(ctx, 1, 0, 0); err != nil || len(got) != 0 {
		t.Fatalf("non-positive limit must answer empty: rows=%d err=%v", len(got), err)
	}
}

// A row that cannot be read fails the page. Skipped, it would also shorten it,
// and a caller stops at a short page: a curtain would miss every row after it.
func TestOwnerRowsAfterFailsOnUnreadableRow(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	if _, err := s.Create(ctx, Download{UserID: 1, InfoHash: "aaaa", Name: "x", Magnet: "m"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"ALTER TABLE downloads ALTER COLUMN name DROP NOT NULL", "UPDATE downloads SET name = NULL"} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.OwnerRowsAfter(ctx, 1, 0, 10); err == nil {
		t.Fatalf("page = %v, want an error", got)
	}
}
