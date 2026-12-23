package downloads

import (
	"context"
	"testing"
)

func TestRepath(t *testing.T) {
	st, ctx := newTestStore(t), context.Background()
	paths := map[string]string{ // before: after
		"/dl/Pack":            "/new/Pack é",
		"/dl/Pack/a/e1.mkv":   "/new/Pack é/a/e1.mkv",
		"/dl/Pack/Pack/e.mkv": "/new/Pack é/Pack/e.mkv",
		"/dl/Pack 2/e1.mkv":   "/dl/Pack 2/e1.mkv",
		"/dl/Pack_/e1.mkv":    "/dl/Pack_/e1.mkv",
		"":                    "",
	}
	rows, i := map[int]string{}, 0
	for path, want := range paths {
		i++
		d, err := st.Create(ctx, Download{UserID: 1, InfoHash: "aa", FileIndex: i, FilePath: path, Magnet: "m"})
		if err != nil {
			t.Fatal(err)
		}
		rows[d.ID] = want
	}
	moved, err := st.Repath(ctx, "/dl/Pack/", "/new/Pack é")
	if err != nil || len(moved) != 3 {
		t.Fatalf("moved = %+v, %v", moved, err)
	}
	for _, d := range moved {
		if d.FilePath != rows[d.ID] {
			t.Errorf("returned %q, want %q", d.FilePath, rows[d.ID])
		}
	}
	for id, want := range rows {
		if d, err := st.Get(ctx, 1, id); err != nil || d.FilePath != want {
			t.Errorf("row %d = %+v, %v, want %q", id, d, err, want)
		}
	}
	for _, from := range []string{"", "/"} {
		if moved, err := st.Repath(ctx, from, "/new"); err != nil || moved != nil {
			t.Errorf("from %q: %v, %v", from, moved, err)
		}
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.Repath(done, "/new", "/x"); err == nil {
		t.Error("no error from a canceled call")
	}
}
