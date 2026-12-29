package downloads

import "testing"

func TestOtherUserSeeds(t *testing.T) {
	const hash = "abcdef0123456789abcdef0123456789abcdef01"
	store := newTestStore(t)
	d, err := store.Create(t.Context(), Download{UserID: 7, InfoHash: hash, FileIndex: 1, Magnet: "m"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(when string, user int, want bool) {
		t.Helper()
		got, err := store.OtherUserSeeds(t.Context(), hash, user)
		if err != nil || got != want {
			t.Errorf("%s, seen by user %d = %v, %v; want %v", when, user, got, err, want)
		}
	}
	archive := func(archived bool) {
		t.Helper()
		if _, err := store.SetArchivedScoped(t.Context(), 7, d.ID, false, archived); err != nil {
			t.Fatal(err)
		}
	}

	check("unfinished", 1, false)
	if err := store.SetStatus(t.Context(), 7, d.ID, StatusCompleted); err != nil {
		t.Fatal(err)
	}
	check("completed", 1, true)
	check("own row", 7, false)
	archive(true)
	check("archived", 1, false)
	archive(false)
	check("unarchived", 1, true)
	if err := store.StopSeed(t.Context(), 7, d.ID); err != nil {
		t.Fatal(err)
	}
	check("stopped", 1, false)
}
