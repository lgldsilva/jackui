package downloads

import (
	"errors"
	"slices"
	"testing"
)

func onlyNewReq(hash string, files ...int) AddParams {
	p := addReq(files...)
	p.InfoHash, p.OnlyNewFiles = hash, true
	return p
}

func TestOnlyNewFilesOptionsReachOnlyANewTorrent(t *testing.T) {
	s := newTestStore(t)
	p := onlyNewReq("a1", 1)
	p.Priority, p.SeedAfter = PriorityLow, new(true)
	first := mustAddParams(t, s, p)
	if first.OptionsIgnored || first.Rows[0].Priority != PriorityLow || !first.Rows[0].SeedAfter {
		t.Fatalf("a new torrent did not get its options: %+v", first)
	}
	mustAddParams(t, s, onlyNewReq("a2", 1))
	place := *first.Rows[0].QueuedSince

	more := onlyNewReq("a1", 1, 2)
	more.Priority, more.QueueTop = PriorityHigh, true
	res := mustAddParams(t, s, more)
	if !res.OptionsIgnored || res.Created != 1 || res.Rows[0].Priority != PriorityLow {
		t.Fatalf("the torrent's own priority was not kept: %+v", res)
	}
	old, err := s.Get(t.Context(), 1, first.Rows[0].ID)
	if err != nil || old.Priority != PriorityLow || !old.QueuedSince.Equal(place) {
		t.Fatalf("the existing row changed: %+v, %v", old, err)
	}
	if res := mustAddParams(t, s, more); !res.OptionsIgnored || len(res.Rows) != 0 {
		t.Fatalf("nothing new still ignores the options: %+v", res)
	}
	paused := onlyNewReq("a1", 3)
	paused.Paused = true
	if res := mustAddParams(t, s, paused); res.OptionsIgnored || res.Rows[0].Status != StatusPaused {
		t.Fatalf("paused applies to the new file: %+v", res)
	}
}

// Episodes are sent one torrent at a time and the scheduler may run in
// between: each one waits behind those sent before it, ahead of the rest.
func TestQueueTopAfterKeepsTheOrderSent(t *testing.T) {
	s := newTestStore(t)
	for _, h := range []string{"old1", "old2"} {
		mustAddParams(t, s, onlyNewReq(h, 0))
	}
	var sent []string
	for i, h := range []string{"e1", "e2", "e3"} {
		p := onlyNewReq(h, 0)
		p.QueueTop, p.TopAfter = true, slices.Clone(sent)
		row := mustAddParams(t, s, p).Rows[0]
		sent = append(sent, h)
		if got := queue(t, s); !slices.Equal(got[:len(sent)], sent) {
			t.Fatalf("queue after %s = %v, want %v first", h, got, sent)
		}
		if i == 0 { // a free slot takes the first episode at once
			if err := s.SetStatus(t.Context(), 1, row.ID, StatusDownloading); err != nil {
				t.Fatal(err)
			}
			if err := s.SetStatus(t.Context(), 1, row.ID, StatusQueued); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got, want := queue(t, s), []string{"e1", "e2", "e3", "old1", "old2"}; !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	bad := onlyNewReq("e4", 0)
	bad.TopAfter = sent
	if _, ok := errors.AsType[InvalidAddError](func() error { _, err := s.Add(t.Context(), bad); return err }()); !ok {
		t.Fatal("torrents to queue after make no sense without queueTop")
	}
}

func TestOnlyNewFilesFollowTheTorrentsFolder(t *testing.T) {
	s := newTestStore(t)
	p := onlyNewReq("a1", 1)
	p.DestBase, p.DestSubdir = "/media", "Show/Season 01"
	mustAddParams(t, s, p)

	p = onlyNewReq("a1", 2)
	p.DestBase = "/other"
	refused := errors.New("folder refused")
	p.AllowDest = func(base, sub string) error {
		if base != "/media" || sub != "Show/Season 01" {
			t.Errorf("judged %q %q", base, sub)
		}
		return refused
	}
	if _, err := s.Add(t.Context(), p); !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the refusal of the inherited folder", err)
	}
	p.AllowDest = nil
	if row := mustAddParams(t, s, p).Rows[0]; row.DestBase != "/media" || row.DestSubdir != "Show/Season 01" {
		t.Fatalf("row = %+v", row)
	}

	other := addReq(3) // an ordinary add may still name another folder
	other.InfoHash, other.DestBase = "a1", "/other"
	mustAddParams(t, s, other)
	// Unfinished files all go to the first row's folder: naming the other one
	// would not be honoured, so it is not offered.
	p = onlyNewReq("a1", 4)
	p.DestBase = "/other"
	if row := mustAddParams(t, s, p).Rows[0]; row.DestBase != "/media" {
		t.Fatalf("the new file would not go where its row says: %+v", row)
	}
	// A running row decides, however new it is: its folder is being written.
	rows := mustList(t, s)
	for _, row := range rows {
		status := StatusPaused
		if row.DestBase == "/other" {
			status = StatusDownloading
		}
		if err := s.SetStatus(t.Context(), 1, row.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	p = onlyNewReq("a1", 6)
	if row := mustAddParams(t, s, p).Rows[0]; row.DestBase != "/other" {
		t.Fatalf("the new file would not join the running torrent: %+v", row)
	}
	for _, row := range mustList(t, s) {
		if err := s.SetStatus(t.Context(), 1, row.ID, StatusCompleted); err != nil {
			t.Fatal(err)
		}
	}
	p = onlyNewReq("a1", 5)
	_, err := s.Add(t.Context(), p)
	conflict, ok := errors.AsType[*DestConflictError](err)
	want := []Dest{{"/media", "Show/Season 01"}, {"/other", ""}}
	if !ok || !slices.Equal(conflict.Dests, want) || conflict.Error() == "" {
		t.Fatalf("err = %v, want a choice between %v", err, want)
	}
	p.DestBase = "/other"
	if row := mustAddParams(t, s, p).Rows[0]; row.DestBase != "/other" {
		t.Fatalf("the chosen folder was not used: %+v", row)
	}
}

func mustList(t *testing.T, s *Store) []Download {
	t.Helper()
	rows, err := s.List(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
