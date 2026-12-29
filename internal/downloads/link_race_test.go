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
