package downloads

import (
	"database/sql"
	"errors"
	"testing"
)

func TestLinkRowCannotRecreateOrReplaceDownload(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	d := Download{ID: 12, UserID: 1, InfoHash: "old", FileIndex: 0, Magnet: "m"}
	for _, state := range []string{"removed", "readded", "paused", "archived", "active"} {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM downloads"); err != nil {
			t.Fatal(err)
		}
		if state != "removed" {
			status := StatusDownloading
			if state == "paused" {
				status = StatusPaused
			}
			if err := s.db.QueryRowContext(ctx, `INSERT INTO downloads(user_id,info_hash,file_index,magnet,name,file_path,file_size,status,archived_at)
				VALUES(1,'old',0,'m','movie','',0,?,CASE WHEN ? THEN CURRENT_TIMESTAMP END) RETURNING id`, status, state == "archived").Scan(&d.ID); err != nil {
				t.Fatal(err)
			}
			if state == "readded" {
				d.ID += 100
			}
		}
		id, err := s.linkRow(ctx, s.db, d, "/existing", 12)
		if state == "active" {
			if id != d.ID || err != nil {
				t.Fatalf("active: %d, %v", id, err)
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("%s: linked id %d, err %v", state, id, err)
		}
	}
}

func TestListTouchingIncludesOlderLinkAtAlias(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	var id int
	if err := s.db.QueryRowContext(ctx, `INSERT INTO downloads(user_id,info_hash,file_index,magnet,name,file_path,file_size)
		VALUES(2,'other',0,'m','movie','',0) RETURNING id`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.linkRow(ctx, s.db, Download{UserID: 2, InfoHash: "other"}, "/alias/movie", 12); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListTouching(ctx, id, Download{UserID: 1, InfoHash: "mine", FilePath: "/original/movie"})
	if err != nil || len(rows) != 1 || rows[0].ID != id || !rows[0].Linked {
		t.Fatalf("old linked row not refreshed: %+v, %v", rows, err)
	}
}

// The row was paused while its init looked for an identical file: the init must
// stop there, and the row stays as the user left it.
func TestLinkMatchStopsForARowNoLongerActive(t *testing.T) {
	s, ctx := newTestStore(t), t.Context()
	data := make([]byte, 4*1024)
	for i := range data {
		data[i] = byte(i % 251)
	}
	size := int64(len(data))
	if _, err := s.CreateLinked(ctx, Download{UserID: 1, InfoHash: "orig", Magnet: "m"}, writeTmp(t, data), size); err != nil {
		t.Fatal(err)
	}
	d, err := s.Create(ctx, Download{UserID: 1, InfoHash: "new", Magnet: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, 1, d.ID, StatusPaused); err != nil {
		t.Fatal(err)
	}
	w := &Worker{store: s}
	if !w.linkMatch(d, size, pieceCheckOver(data, 1024)) {
		t.Error("the init must not go on with a paused row")
	}
	if got := wantRow(t, s, *d, StatusPaused); got.Linked || got.FilePath != "" {
		t.Errorf("a paused row was linked: %+v", got)
	}
	if w.linkMatch(&Download{UserID: 1, InfoHash: "new"}, size, pieceCheckOver(data, 1024)) {
		t.Error("a row without an id cannot be linked")
	}
}
