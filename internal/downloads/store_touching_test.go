package downloads

import (
	"context"
	"slices"
	"testing"
)

func TestListTouching(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	add := func(index int, hash, path, dest string) int {
		d, err := st.Create(ctx, Download{UserID: 1, InfoHash: hash, FileIndex: index, FilePath: path, Magnet: "m"})
		if err == nil {
			err = st.SetCompletionDest(ctx, 1, d.ID, dest)
		}
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	same := add(0, "aa", "/elsewhere/x", "")
	at := add(0, "bb", "/dl/Pack", "")
	under := add(0, "cc", "/dl/Pack/e1.mkv", "")
	headed := add(0, "dd", "", "/dl/Dest")
	unrelated := add(0, "ee", "/dl/Pack 2/e1.mkv", "/dl/Dest 2")
	last := unrelated
	newer := add(0, "ff", "", "")

	rows, err := st.ListTouching(ctx, last, Download{InfoHash: "AA", FilePath: "/dl/Pack", CompletionDest: "/dl/Dest"})
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, d := range rows {
		got = append(got, d.ID)
	}
	slices.Sort(got)
	if want := []int{same, at, under, headed, newer}; !slices.Equal(got, want) {
		t.Fatalf("ListTouching = %v, want %v", got, want)
	}
	// A download without paths touches only its torrent.
	if rows, err = st.ListTouching(ctx, newer, Download{InfoHash: "ee"}); err != nil || len(rows) != 1 || rows[0].ID != unrelated {
		t.Fatalf("ListTouching = %v, %v", rows, err)
	}
	if all, err := st.ListAllStrict(ctx); err != nil || len(all) != 6 {
		t.Fatalf("ListAllStrict = %d rows, %v", len(all), err)
	}
	// Several downloads at once: what touches any of them, each row once.
	rows, err = st.ListTouching(ctx, newer, Download{InfoHash: "bb", FilePath: "/dl/Pack"}, Download{InfoHash: "x", CompletionDest: "/dl/Dest"})
	if err != nil || len(rows) != 3 {
		t.Fatalf("ListTouching of two = %v, %v", rows, err)
	}
	if rows, err = st.ListTouching(ctx, 0); err != nil || len(rows) != 0 {
		t.Fatalf("ListTouching of none = %v, %v", rows, err)
	}
}
