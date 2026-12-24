package streamer

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// TestFavoritesSameNameTwoUsers is the regression test for the old schema in
// which favorites had PRIMARY KEY (name) alone: when user B favorited a name
// user A already had, Add's ON CONFLICT(name) DO UPDATE SET user_id =
// excluded.user_id REASSIGNED the single global row to B and A's List silently
// lost the favorite. With PK (user_id, name) each user owns an independent row.
func TestFavoritesSameNameTwoUsers(t *testing.T) {
	f := newTestFavorites(t)
	if err := f.Add(context.Background(), "shared movie", "hS", "magnet:S", "manual", 1); err != nil {
		t.Fatalf("user 1 Add: %v", err)
	}
	if err := f.Add(context.Background(), "shared movie", "hS", "magnet:S", "manual", 2); err != nil {
		t.Fatalf("user 2 Add: %v", err)
	}

	listA, err := f.List(context.Background(), 1, false, false)
	if err != nil {
		t.Fatalf("List user 1: %v", err)
	}
	if len(listA) != 1 || listA[0].UserID != 1 {
		t.Fatalf("user 1 lost the favorite when user 2 added the same name: %+v", listA)
	}
	listB, err := f.List(context.Background(), 2, false, false)
	if err != nil {
		t.Fatalf("List user 2: %v", err)
	}
	if len(listB) != 1 || listB[0].UserID != 2 {
		t.Fatalf("user 2 favorite missing: %+v", listB)
	}
	all, err := f.List(context.Background(), 0, true, false)
	if err != nil {
		t.Fatalf("List all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("admin view: expected one row per user (2), got %d", len(all))
	}
}

// TestFavoritesUnfavoriteByOneKeepsOther: user B unfavoriting a shared name
// must delete only B's row — user A's favorite has to survive.
func TestFavoritesUnfavoriteByOneKeepsOther(t *testing.T) {
	f := newTestFavorites(t)
	f.Add(context.Background(), "shared movie", "hS", "magnet:S", "manual", 1)
	f.Add(context.Background(), "shared movie", "hS", "magnet:S", "manual", 2)

	if err := f.Remove(context.Background(), "shared movie", 2, false); err != nil {
		t.Fatalf("Remove user 2: %v", err)
	}
	if !f.IsFavoriteOf(context.Background(), "shared movie", 1) {
		t.Fatal("user 1 favorite must survive user 2's unfavorite")
	}
	if f.IsFavoriteOf(context.Background(), "shared movie", 2) {
		t.Fatal("user 2 favorite should be gone after Remove")
	}
	listA, err := f.List(context.Background(), 1, false, false)
	if err != nil {
		t.Fatalf("List user 1: %v", err)
	}
	if len(listA) != 1 || listA[0].UserID != 1 {
		t.Fatalf("user 1 should still list exactly their own favorite, got %+v", listA)
	}
}

// TestFavoritesSchemaPKIsUserAndName pins the migration: the favorites PRIMARY
// KEY must span (user_id, name), not name alone. Scoped to current_schema()
// because every dbtest process migrates its own schema in the shared database.
func TestFavoritesSchemaPKIsUserAndName(t *testing.T) {
	pool := dbtest.NewDB(t)
	rows, err := pool.Query(`
		SELECT kcu.column_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
		  ON tc.constraint_name = kcu.constraint_name
		 AND tc.table_schema = kcu.table_schema
		WHERE tc.constraint_type = 'PRIMARY KEY'
		  AND tc.table_name = 'favorites'
		  AND tc.table_schema = current_schema()
		ORDER BY kcu.ordinal_position`)
	if err != nil {
		t.Fatalf("query PK columns: %v", err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatalf("scan PK column: %v", err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate PK columns: %v", err)
	}
	if len(cols) != 2 || cols[0] != "user_id" || cols[1] != "name" {
		t.Fatalf("favorites PK must be (user_id, name), got %v", cols)
	}
}

// A name does not identify a torrent: only the user's favorite of that very
// info_hash goes, whatever the case it was stored in.
func TestRemoveTorrentOnlyTheUsersFavoriteOfThatHash(t *testing.T) {
	ctx := context.Background()
	const name = "Show S01"
	for _, tc := range []struct {
		title, saved, asked string
		kept                bool
	}{
		{"same hash", "abc123", "abc123", false},
		{"same hash in another case", "ABC123", "abc123", false},
		{"another hash", "def456", "abc123", true},
		{"favorite without a hash", "", "abc123", true},
		{"unknown hash", "abc123", "", true},
		{"neither has a hash", "", "", true},
	} {
		t.Run(tc.title, func(t *testing.T) {
			f := newTestFavorites(t)
			for _, user := range []int{1, 2} {
				if err := f.Add(ctx, name, tc.saved, "", "manual", user); err != nil {
					t.Fatalf("Add: %v", err)
				}
			}
			if err := f.RemoveTorrent(ctx, name, tc.asked, 1); err != nil {
				t.Fatalf("RemoveTorrent: %v", err)
			}
			mine, err := f.List(ctx, 1, false, false)
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if got := len(mine) == 1; got != tc.kept {
				t.Errorf("favorite kept = %v, want %v", got, tc.kept)
			}
			other, err := f.List(ctx, 2, false, false)
			if err != nil || len(other) != 1 {
				t.Errorf("the other user has %d favorites (%v), want 1", len(other), err)
			}
		})
	}
}

func TestRemoveTorrentNilStore(t *testing.T) {
	var f *FavoritesStore
	if err := f.RemoveTorrent(context.Background(), "x", "abc123", 1); err != nil {
		t.Fatalf("RemoveTorrent on a nil store: %v", err)
	}
}
