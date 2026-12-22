package watchlist

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/jackett"
)

func release(i int) jackett.Result {
	return jackett.Result{
		InfoHash: fmt.Sprintf("h%02d", i), Title: fmt.Sprintf("Q.E%02d.1080p", i), Tracker: "trk",
		MagnetURI: fmt.Sprintf("magnet:%d", i), Seeders: 5, Size: 10,
	}
}

func releases(n int) []jackett.Result {
	out := make([]jackett.Result, n)
	for i := range out {
		out[i] = release(i)
	}
	return out
}

func (e *recorderEnqueuer) hashes() []string {
	out := []string{}
	for _, c := range e.calls {
		out = append(out, c.infoHash)
	}
	return out
}

func wantHashes(t *testing.T, e *recorderEnqueuer, want ...string) {
	t.Helper()
	if got := e.hashes(); !slices.Equal(got, want) {
		t.Fatalf("enqueued %v, want %v", got, want)
	}
}

// burst is an auto-downloading watchlist past its baseline whose next pass
// finds n releases at once.
func burst(t *testing.T, n int) (*Store, *Worker, *recorderEnqueuer, *Watchlist) {
	t.Helper()
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.RunOnce() // baseline
	w.searcher.(*fakeSearcher).results = releases(n)
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02")
	wl, err := s.Get(context.Background(), 1, mustFirstID(t, s, 1))
	if err != nil {
		t.Fatal(err)
	}
	return s, w, enq, wl
}

func TestBacklogIsQueuedByLaterPassesThreeAtATime(t *testing.T) {
	s, w, enq, wl := burst(t, 8)
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04", "h05")
	if c := enq.calls[3]; c != (enqueueCall{1, "h03", "Q.E03.1080p", "magnet:3", "trk"}) {
		t.Errorf("a release from the backlog was queued as %+v", c)
	}
	// One left in the backlog's third pass: a new release shares the cap.
	w.searcher.(*fakeSearcher).results = releases(11)
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04", "h05", "h06", "h07", "h08")
	w.RunOnce()
	w.RunOnce()
	if got := enq.hashes(); len(got) != 11 || len(slices.Compact(slices.Sorted(slices.Values(got)))) != 11 {
		t.Fatalf("enqueued %v, want 11 releases once each", got)
	}
	hits, err := s.Hits(context.Background(), 1, wl.ID, 50)
	if err != nil || len(hits) != 11 {
		t.Fatalf("hits: %d, %v", len(hits), err)
	}
	for _, h := range hits {
		if !h.AutoDownloaded {
			t.Errorf("%s was queued but is not shown as such", h.InfoHash)
		}
	}
}

// The releases are already known, so a search that fails must not hold them.
func TestBacklogIsQueuedWhenTheSearchFails(t *testing.T) {
	_, w, enq, _ := burst(t, 5)
	w.searcher = wlmErrSearcher{}
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04")
}

func TestBacklogOnlyHoldsWhatWouldBeDownloaded(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1, MinResolution: "1080p"}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.RunOnce() // baseline
	low, noMagnet := release(3), release(4)
	low.Title = "Q.E03.720p"
	noMagnet.MagnetURI = ""
	w.searcher.(*fakeSearcher).results = append(releases(3), low, noMagnet)
	w.RunOnce()
	if rows := waiting(t, s, mustFirstID(t, s, 1)); len(rows) != 0 {
		t.Fatalf("backlog = %+v, want nothing", rows)
	}
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02")
}

func TestBacklogAppliesTheCurrentFilters(t *testing.T) {
	for name, p := range map[string]Params{
		"quality": {MinSeeders: 1, MinResolution: "2160p"},
		"seeders": {MinSeeders: 6},
	} {
		t.Run(name, func(t *testing.T) {
			s, w, enq, wl := burst(t, 5)
			if err := s.Update(context.Background(), 1, wl.ID, autoParams("q", p)); err != nil {
				t.Fatal(err)
			}
			w.RunOnce()
			wantHashes(t, enq, "h00", "h01", "h02")
			if rows := waiting(t, s, wl.ID); len(rows) != 0 {
				t.Fatalf("refused releases still wait: %+v", rows)
			}
		})
	}
}

func TestBacklogIsDroppedWithTheWatch(t *testing.T) {
	ctx := context.Background()
	update := func(p Params) func(*Store, int) error {
		return func(s *Store, id int) error { return s.Update(ctx, 1, id, p) }
	}
	for name, change := range map[string]func(*Store, int) error{
		"query changed":    update(autoParams("other", Params{MinSeeders: 1})),
		"category changed": update(autoParams("q", Params{MinSeeders: 1, Category: "5000"})),
		"disabled":         update(params("q", "", 1, "")),
		"deleted":          func(s *Store, id int) error { return s.Delete(ctx, 1, id) },
	} {
		t.Run(name, func(t *testing.T) {
			s, w, enq, wl := burst(t, 5)
			if err := change(s, wl.ID); err != nil {
				t.Fatal(err)
			}
			var left int
			if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM watchlist_backlog`).Scan(&left); err != nil || left != 0 {
				t.Fatalf("%d releases still wait, %v", left, err)
			}
			// Going back to how it was must not bring the old releases back.
			_ = s.Update(ctx, 1, wl.ID, autoParams("q", Params{MinSeeders: 1}))
			w.RunOnce()
			w.RunOnce()
			wantHashes(t, enq, "h00", "h01", "h02")
		})
	}
}

func TestBacklogSurvivesOtherEdits(t *testing.T) {
	s, w, enq, wl := burst(t, 4)
	if err := s.Update(context.Background(), 1, wl.ID, autoParams("q", Params{MinSeeders: 2, NtfyTopic: "x"})); err != nil {
		t.Fatal(err)
	}
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03")
}

// An older release edits a watch without knowing the backlog: nothing
// that waited under the old search may be queued.
func TestBacklogIgnoresWhatAnOlderReleaseLeft(t *testing.T) {
	for name, edit := range map[string]string{
		"query":    `UPDATE watchlists SET query='other'`,
		"disabled": `UPDATE watchlists SET auto_download=0`,
		"category": `UPDATE watchlists SET category='5000'`,
	} {
		t.Run(name, func(t *testing.T) {
			s, w, enq, _ := burst(t, 5)
			if _, err := s.db.ExecContext(context.Background(), edit); err != nil {
				t.Fatal(err)
			}
			w.RunOnce()
			w.RunOnce()
			wantHashes(t, enq, "h00", "h01", "h02")
		})
	}
}

// A pass works on the watch as it read it; one edited meanwhile must not keep
// that pass's surplus for later.
func TestSurplusOfAnEditedWatchIsNotKept(t *testing.T) {
	ctx := context.Background()
	for name, now := range map[string]Params{
		"query":    autoParams("other", Params{MinSeeders: 1}),
		"category": autoParams("q", Params{MinSeeders: 1, Category: "5000"}),
		"disabled": params("q", "", 1, ""),
	} {
		t.Run(name, func(t *testing.T) {
			s, _, _, stale := burst(t, 3)
			if err := s.Update(ctx, 1, stale.ID, now); err != nil {
				t.Fatal(err)
			}
			if isNew, err := s.markSeenForLater(ctx, stale, release(9)); err != nil || !isNew {
				t.Fatalf("markSeenForLater = %v, %v", isNew, err)
			}
			var left int
			if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM watchlist_backlog`).Scan(&left); err != nil || left != 0 {
				t.Fatalf("%d releases wait, %v", left, err)
			}
		})
	}
	s, _, _, gone := burst(t, 3)
	if err := s.Delete(ctx, 1, gone.ID); err != nil {
		t.Fatal(err)
	}
	if isNew, err := s.markSeenForLater(ctx, gone, release(9)); err == nil || isNew {
		t.Fatalf("a deleted watch recorded a release: %v, %v", isNew, err)
	}
}

// An edit in progress decides first: reading the watch as it was would put the
// surplus of the old query in the backlog the edit has just emptied.
func TestSurplusWaitsForAnEditInProgress(t *testing.T) {
	s, _, _, wl := burst(t, 3)
	ctx := context.Background()
	edit, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = edit.Rollback() }()
	if _, err := edit.ExecContext(ctx, `UPDATE watchlists SET query='other' WHERE id=?`, wl.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.markSeenForLater(ctx, wl, release(9))
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("recorded without waiting for the edit (%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := edit.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM watchlist_backlog`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d releases wait, %v", left, err)
	}
}

func TestBacklogWaitsWhileTheQueueRefuses(t *testing.T) {
	s, w, enq, wl := burst(t, 5)
	enq.err = errors.New("queue away")
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04") // once each in a pass
	if rows := waiting(t, s, wl.ID); len(rows) != 2 {
		t.Fatalf("%d releases wait, want both", len(rows))
	}
	enq.err = nil
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04", "h03", "h04")
}

func TestBacklogStoreErrors(t *testing.T) {
	s, w, enq, wl := burst(t, 5)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.markSeenForLater(ctx, wl, release(9)); err == nil {
		t.Error("markSeenForLater ignored a cancelled context")
	}
	if _, err := s.backlog(ctx, wl.ID); err == nil {
		t.Error("backlog ignored a cancelled context")
	}
	w.drainBacklog(ctx, wl, newAutoPass())
	wantHashes(t, enq, "h00", "h01", "h02")

	if w.arm(ctx, wl) {
		t.Error("a watch that could not be checked in is searched all the same")
	}
	w.seedBaseline(ctx, wl, releases(9))
	if hits, err := s.Hits(context.Background(), 1, wl.ID, 50); err != nil || len(hits) != 5 {
		t.Errorf("a cancelled baseline recorded %d hits, %v", len(hits), err)
	}
}

func waiting(t *testing.T, s *Store, id int) []jackett.Result {
	t.Helper()
	rows, err := s.backlog(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// flakySearcher runs onSearch once, then answers "new" with its results and
// any query with its error.
type flakySearcher struct {
	onSearch func()
	err      error
	results  []jackett.Result
	queries  []string
}

func (f *flakySearcher) Search(query, _ string, _ []string) ([]jackett.Result, error) {
	f.queries = append(f.queries, query)
	if hook := f.onSearch; hook != nil {
		f.onSearch = nil
		hook()
	}
	if query != "new" || f.err != nil {
		return nil, f.err
	}
	return f.results, f.err
}

func flakyWorker(s *Store, srch *flakySearcher) (*Worker, *recorderEnqueuer) {
	enq := &recorderEnqueuer{}
	w := NewWorker(s, srch, &recorderNotifier{}, "", 0)
	w.SetEnqueuer(enq)
	return w, enq
}

// Everything matches a watch without a baseline: taking none because the first
// search failed would download the whole result set, three at a time.
func TestBaselineIsTakenByTheFirstSearchThatAnswers(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("new", Params{MinSeeders: 1}))
	srch := &flakySearcher{err: errors.New("jackett away"), results: releases(5)}
	w, enq := flakyWorker(s, srch)
	w.RunOnce()
	if due, err := s.ListDue(context.Background(), time.Now()); err != nil || len(due) != 0 {
		t.Fatalf("a failed baseline left the watch due: %+v, %v", due, err)
	}
	srch.err = nil
	w.RunOnce()
	wantHashes(t, enq)
	srch.results = releases(6)
	w.RunOnce()
	wantHashes(t, enq, "h05")
}

// The query changes while its watch is being searched, or while an earlier
// watch of the same pass is: either way the new query starts from a baseline.
func TestQueryEditedDuringAPassStillGetsItsBaseline(t *testing.T) {
	ctx := context.Background()
	for name, behindAnother := range map[string]bool{"during its search": false, "during another search": true} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			if behindAnother {
				mustCreate(t, s, 1, params("first", "", 1, ""))
			}
			wl, err := s.Create(ctx, 1, autoParams("old", Params{MinSeeders: 1}))
			if err != nil {
				t.Fatal(err)
			}
			if behindAnother {
				primeChecked(t, s, wl.ID)
			}
			srch := &flakySearcher{results: releases(5), onSearch: func() {
				if err := s.Update(ctx, 1, wl.ID, autoParams("new", Params{MinSeeders: 1})); err != nil {
					t.Error(err)
				}
			}}
			w, enq := flakyWorker(s, srch)
			w.RunOnce()
			w.RunOnce()
			wantHashes(t, enq)
			srch.results = releases(6)
			w.RunOnce()
			wantHashes(t, enq, "h05")
		})
	}
}

func TestWatchDeletedDuringAPassIsNotSearched(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, params("first", "", 1, ""))
	wl, err := s.Create(context.Background(), 1, params("gone", "", 1, ""))
	if err != nil {
		t.Fatal(err)
	}
	srch := &flakySearcher{onSearch: func() { _ = s.Delete(context.Background(), 1, wl.ID) }}
	w, _ := flakyWorker(s, srch)
	w.RunOnce()
	if !slices.Equal(srch.queries, []string{"first"}) {
		t.Fatalf("searched %v, want only the watch that remains", srch.queries)
	}
}
