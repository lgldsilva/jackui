package driveplayback

import (
	"testing"
	"time"
)

func TestAllowed(t *testing.T) {
	f := newFixture(t, false)
	ask := func(user, file int, onDisk bool) bool {
		t.Helper()
		ok, err := f.g.Allowed(t.Context(), user, of(hashA, 0).hash, file, onDisk)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	f.destination("films", "/drive/films")
	seed := f.row(dl{path: "/drive/films/a.mkv", keep: true})
	f.intent("films", seed)
	if ask(other, 0, true) || ask(other, 0, false) {
		t.Error("no grant, no download: refused")
	}
	if !ask(boss, 0, true) || !ask(other, 1, true) {
		t.Error("an administrator, and a file with no copy, are free")
	}
	f.grant(other, "films")
	if !ask(other, 0, true) {
		t.Error("the grant opens it")
	}
	f.sql(`DELETE FROM publication_drive_grants`)
	if ask(other, 0, false) {
		t.Error("a revoked grant still opens it")
	}
	f.row(dl{user: other, path: "/dl/a.mkv"})
	if !ask(other, 0, false) || ask(other, 0, true) {
		t.Error("the row of one's own download is enough only for what is already open")
	}
	// The seed goes away under a playback: what it was made from still counts.
	f.sql(`DELETE FROM downloads`)
	for range 3 {
		f.clock = f.clock.Add(recentFor - time.Minute)
		if ask(other, 0, false) || !ask(boss, 0, false) {
			t.Error("the copy was forgotten while it was being played")
		}
	}
	_ = f.db.Close()
	if ok, err := f.g.Allowed(t.Context(), boss, of(hashA, 0).hash, 0, true); ok || err == nil {
		t.Error("no database, no answer")
	}
}
