package downloads

import (
	"strings"
	"testing"
)

// Every way in stores the hash in lower case, however it was asked for.
func TestInfoHashIsStoredInLowerCase(t *testing.T) {
	s := newTestStore(t)
	upper := strings.ToUpper(testHashHex)
	base := Download{UserID: 1, InfoHash: upper, Name: "n", Magnet: "m", FilePath: "/x/f"}
	at := func(file int) Download { d := base; d.FileIndex = file; return d }
	batch := at(2)
	res, err := s.BatchCreate(t.Context(), []Download{batch})
	if err != nil {
		t.Fatal(err)
	}
	created, err := s.Create(t.Context(), at(0))
	if err != nil {
		t.Fatal(err)
	}
	linked, err := s.CreateLinked(t.Context(), at(1), "/x/linked", 5)
	if err != nil {
		t.Fatal(err)
	}
	seeding, err := s.CreateSeedingFromFile(t.Context(), at(3))
	if err != nil {
		t.Fatal(err)
	}
	watch := base
	watch.UserID = 2
	watched, _, err := s.EnqueueWatched(t.Context(), watch, WatchOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]*Download{"create": created, "batch": res.Rows[0], "linked": linked, "seeding": seeding, "watched": watched} {
		if d.InfoHash != testHashHex {
			t.Errorf("%s: info hash = %q", name, d.InfoHash)
		}
	}
}

// A row from before that rule is still the same download.
func TestUpperCaseRowIsFoundAgain(t *testing.T) {
	s := newTestStore(t)
	upper := strings.ToUpper(testHashHex)
	first, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: testHashHex, Name: "n", Magnet: "m", Category: "films"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET info_hash = ?`, upper); err != nil {
		t.Fatal(err)
	}
	for _, hash := range []string{upper, testHashHex} {
		d := Download{UserID: 1, InfoHash: hash, Name: "n", Magnet: "m"}
		again, err := s.Create(t.Context(), d)
		if err != nil || again.ID != first.ID {
			t.Errorf("create %s = %+v, %v; want row %d", hash, again, err, first.ID)
		}
		if linked, err := s.CreateLinked(t.Context(), d, "/x/linked", 5); err != nil || linked.ID != first.ID {
			t.Errorf("link %s = %+v, %v; want row %d", hash, linked, err, first.ID)
		}
		if row, inserted, err := s.EnqueueWatched(t.Context(), d, WatchOptions{}, nil); err != nil || inserted || row.ID != first.ID {
			t.Errorf("watch %s = %+v, %v; want row %d", hash, row, err, first.ID)
		}
		d.FileIndex = 4
		if seed, err := s.CreateSeedingFromFile(t.Context(), Download{UserID: 1, InfoHash: hash, Magnet: "m", FilePath: "/f"}); err != nil || seed.ID != first.ID {
			t.Errorf("seed %s = %+v, %v; want row %d", hash, seed, err, first.ID)
		}
	}
	other, err := s.Create(t.Context(), Download{UserID: 1, InfoHash: upper, FileIndex: 1, Name: "n", Magnet: "m"})
	if err != nil || other.Category != "films" {
		t.Errorf("another file = %+v, %v; want the torrent's category", other, err)
	}
}
