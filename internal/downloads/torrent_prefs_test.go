package downloads

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// wantPrefs checks the stored "down up" limits of readdHash, "-" for a NULL and
// "" for no row.
func wantPrefs(t *testing.T, s *Store, user int, want string) {
	t.Helper()
	var got string
	err := s.db.QueryRowContext(t.Context(), `SELECT COALESCE(down_limit::text, '-') || ' ' || COALESCE(up_limit::text, '-')
		FROM torrent_prefs WHERE user_id=? AND info_hash=?`, user, readdHash).Scan(&got)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("prefs of account %d = %q, want %q", user, got, want)
	}
}

func TestPrefsFollowTheRequests(t *testing.T) {
	s := newTestStore(t)
	add := func(down, up *int64, files ...int) *AddResult {
		p := addReq(files...)
		p.DownLimit, p.UpLimit = down, up
		return mustAddParams(t, s, p)
	}
	add(nil, nil, 0)
	wantPrefs(t, s, 1, "")
	add(new(int64(100)), nil, 0)
	wantPrefs(t, s, 1, "100 -")
	add(nil, new(int64(0)), 1) // another file of the torrent
	wantPrefs(t, s, 1, "100 0")
	add(nil, nil, 1)
	wantPrefs(t, s, 1, "100 0")
	wantPrefs(t, s, 2, "")
}

func TestPrefsEndWithTheLastRow(t *testing.T) {
	s := newTestStore(t)
	p := addReq(0, 1)
	p.DownLimit = new(int64(100))
	rows := mustAddParams(t, s, p).Rows
	p.UserID = 2
	mustAddParams(t, s, p)

	if err := s.Delete(t.Context(), 1, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	wantPrefs(t, s, 1, "100 -")
	if _, err := s.DeleteScoped(t.Context(), 9, rows[1].ID, true); err != nil { // an admin
		t.Fatal(err)
	}
	wantPrefs(t, s, 1, "")
	wantPrefs(t, s, 2, "100 -")
}

// An older release deletes the rows and not the preferences: adding the torrent
// again must not bring back a limit nobody asked for.
func TestPrefsLeftByAnOlderReleaseAreNotInherited(t *testing.T) {
	s := newTestStore(t)
	p := addReq(0)
	p.DownLimit, p.UpLimit = new(int64(100)), new(int64(100))
	mustAddParams(t, s, p)
	if _, err := s.db.ExecContext(t.Context(), `DELETE FROM downloads`); err != nil {
		t.Fatal(err)
	}
	p.DownLimit = nil
	mustAddParams(t, s, p)
	wantPrefs(t, s, 1, "- 100")
}

func TestPrefsOfAnUpperCaseHash(t *testing.T) {
	s := newTestStore(t)
	p := addReq(0)
	p.InfoHash, p.DownLimit = strings.ToUpper(readdHash), new(int64(7))
	row := mustAddParams(t, s, p).Rows[0]
	wantPrefs(t, s, 1, "7 -")
	if err := s.Delete(t.Context(), 1, row.ID); err != nil {
		t.Fatal(err)
	}
	wantPrefs(t, s, 1, "")
}

// Whatever the interleaving, preferences exist exactly while the torrent does.
func TestPrefsUnderConcurrentAddAndDelete(t *testing.T) {
	s := newTestStore(t)
	for i := range 30 {
		p := addReq(0)
		p.DownLimit = new(int64(100))
		row := mustAddParams(t, s, p).Rows[0]
		p.Files = []AddFile{{Index: 1}}
		var wg sync.WaitGroup
		wg.Go(func() {
			if err := s.Delete(t.Context(), 1, row.ID); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if _, err := s.Add(t.Context(), p); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		wantPrefs(t, s, 1, "100 -")
		list, err := s.List(t.Context(), 1)
		if err != nil || len(list) != 1 {
			t.Fatalf("round %d: %d rows, %v", i, len(list), err)
		}
		if err := s.Delete(t.Context(), 1, list[0].ID); err != nil {
			t.Fatal(err)
		}
		wantPrefs(t, s, 1, "")
	}
}

// Rows and preferences change together or not at all.
func TestPrefsFailureUndoesTheRows(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, pool, 1)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	row := mustAddParams(t, s, addReq(0)).Rows[0]
	if _, err := pool.ExecContext(t.Context(), `ALTER TABLE torrent_prefs RENAME TO torrent_prefs_away`); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(t.Context(), 1, row.ID); err == nil {
		t.Error("the delete must fail with its preferences")
	}
	other := addReq(0)
	other.InfoHash = "cc"
	if _, err := s.Add(t.Context(), other); err == nil {
		t.Error("the add must fail with its preferences")
	}
	if list, err := s.List(t.Context(), 1); err != nil || len(list) != 1 || list[0].ID != row.ID {
		t.Fatalf("rows = %+v, %v", list, err)
	}
}
