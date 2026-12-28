package downloads

import "testing"

// Past the size of one List, the oldest rows are still found.
func TestForTorrentsIsNotCutShort(t *testing.T) {
	s := newTestStore(t)
	old := mustAddParams(t, s, onlyNewReq("a1", 1)).Rows[0]
	if _, err := s.SetArchivedScoped(t.Context(), 1, old.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, magnet, name, created_at)
		SELECT 1, 'pack', n, 'x', 1, 'm', 'n', CURRENT_TIMESTAMP + interval '1 hour' FROM generate_series(1, ?) n`, ListMaxResults); err != nil {
		t.Fatal(err)
	}
	for _, row := range mustList(t, s) {
		if row.ID == old.ID {
			t.Fatal("the fixture does not go past one listing")
		}
	}
	got, err := s.ForTorrents(t.Context(), 1, []string{"A1", "none"})
	if err != nil || len(got) != 1 || got[0].ID != old.ID {
		t.Fatalf("rows = %+v, %v", got, err)
	}
	if got, err := s.ForTorrents(t.Context(), 2, []string{"a1"}); err != nil || len(got) != 0 {
		t.Fatalf("another user's rows: %+v, %v", got, err)
	}
}
