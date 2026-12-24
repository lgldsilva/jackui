package downloads

import (
	"context"
	"testing"
	"time"
)

const ownHash = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

func TestOwnFile(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	put := func(user, index int, hash, path, status string, seed bool) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding)
			VALUES(?, ?, ?, ?, 1, 'Pack', 'magnet:?xt=urn:btih:x', ?, ?)`, user, hash, index, path, status, seed); err != nil {
			t.Fatal(err)
		}
	}
	mustUser(t, s, 1)
	mustUser(t, s, 2)
	ask := func(user, index int, rel string) OwnFile {
		t.Helper()
		got, err := s.OwnFile(ctx, user, ownHash, index, func() string { return rel })
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	put(1, FileIndexWholeTorrent, "ABCDEFABCDEFABCDEFABCDEFABCDEFABCDEFABCD", "/bulk/Pack", StatusCompleted, false)
	put(1, 3, ownHash, "/bulk/renamed.mkv", StatusCompleted, false)
	put(1, 4, ownHash, "", StatusQueued, false)
	put(1, 5, ownHash, "/drive/seed.mkv", StatusCompleted, true)
	put(2, 6, ownHash, "/bulk/bia.mkv", StatusCompleted, false)

	for name, tc := range map[string]struct {
		user, index int
		rel         string
		paths       []string
		pending     bool
	}{
		"file row first":         {1, 3, "Pack/x.mkv", []string{"/bulk/renamed.mkv", "/bulk/Pack/x.mkv"}, false},
		"inside the whole one":   {1, 9, "Pack/sub/y.mkv", []string{"/bulk/Pack/sub/y.mkv"}, false},
		"queued file":            {1, 4, "", nil, true},
		"escaping path":          {1, 9, "Pack/../../etc/passwd", nil, false},
		"never the drive copy":   {1, 5, "", nil, false},
		"never another user's":   {1, 6, "", nil, false},
		"the other user's":       {2, 6, "", []string{"/bulk/bia.mkv"}, false},
		"other user, whole pack": {2, 9, "Pack/x.mkv", nil, false},
	} {
		got := ask(tc.user, tc.index, tc.rel)
		if len(got.Paths) != len(tc.paths) || got.Pending != tc.pending {
			t.Errorf("%s: %+v", name, got)
			continue
		}
		for i := range tc.paths {
			if got.Paths[i] != tc.paths[i] {
				t.Errorf("%s: %v, want %v", name, got.Paths, tc.paths)
			}
		}
	}
	if got, err := (*Store)(nil).OwnFile(ctx, 1, ownHash, 0, nil); err != nil || got.Pending || got.Paths != nil {
		t.Errorf("no store: %+v %v", got, err)
	}
}

// relPath may ask the database too: with every connection of the pool held by
// lookups like this one, none could go on.
func TestOwnFileHoldsNoConnectionWhileItAsksForThePath(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status)
		VALUES(1, ?, ?, '/bulk/Pack', 1, 'Pack', 'magnet:?xt=urn:btih:x', ?)`, ownHash, FileIndexWholeTorrent, StatusCompleted); err != nil {
		t.Fatal(err)
	}
	s.db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var asked error
	got, err := s.OwnFile(ctx, 1, ownHash, 0, func() string {
		var one int
		asked = s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
		return "Pack/a.mkv"
	})
	if err != nil || asked != nil || len(got.Paths) != 1 || got.Paths[0] != "/bulk/Pack/a.mkv" {
		t.Fatalf("%+v: %v, path lookup: %v", got, err, asked)
	}
}

func TestOnlyOwner(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	mustUser(t, s, 1)
	mustUser(t, s, 2)
	want := func(when string, user int, only bool) {
		t.Helper()
		if got, err := s.OnlyOwner(ctx, user, ownHash); err != nil || got != only {
			t.Fatalf("%s: user %d = %t (%v)", when, user, got, err)
		}
	}
	add := func(user, index int, status string, seed bool) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, `INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status, keep_seeding)
			VALUES(?, ?, ?, '/x', 1, 'x', 'magnet:?xt=urn:btih:x', ?, ?)`, user, ownHash, index, status, seed); err != nil {
			t.Fatal(err)
		}
	}
	want("no rows", 1, false)
	add(1, 0, StatusQueued, false)
	want("alone", 1, true)
	want("alone", 2, false)
	add(1, 1, StatusCompleted, true)
	want("with a drive copy", 1, false)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM downloads WHERE keep_seeding`); err != nil {
		t.Fatal(err)
	}
	add(2, 0, StatusFailed, false)
	want("shared", 1, false)
	want("shared", 2, false)
	if got, err := (*Store)(nil).OnlyOwner(ctx, 1, ownHash); err != nil || got {
		t.Fatalf("no store: %t %v", got, err)
	}
}

func mustUser(t *testing.T, s *Store, id int) {
	t.Helper()
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO users(id, username, password_hash, role, status) VALUES(?, ?, 'x', 'user', 'active') ON CONFLICT DO NOTHING`,
		id, "own-"+string(rune('a'+id))); err != nil {
		t.Fatal(err)
	}
}
