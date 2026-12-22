package watchlist

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// funcSearcher answers each search with a function.
type funcSearcher func(query, category string) ([]jackett.Result, error)

func (f funcSearcher) Search(query, category string, _ []string) ([]jackett.Result, error) {
	return f(query, category)
}

// answers always finds the same releases.
func answers(rs []jackett.Result) funcSearcher {
	return func(string, string) ([]jackett.Result, error) { return rs, nil }
}

func withSeeders(rs []jackett.Result, n int) []jackett.Result {
	for i := range rs {
		rs[i].Seeders = n
	}
	return rs
}

func editTo(t *testing.T, s *Store, id int, p Params) {
	t.Helper()
	if err := s.Update(context.Background(), 1, id, p); err != nil {
		t.Fatal(err)
	}
}

func passes(w *Worker, n int) {
	for range n {
		w.RunOnce()
	}
}

// A search that now reaches releases it never showed must record them first:
// they are old, however new they look.
func TestWideningTheSearchTakesANewBaseline(t *testing.T) {
	for name, p := range map[string]Params{
		"category":    {MinSeeders: 5, Category: "5000"},
		"min seeders": {MinSeeders: 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 5}))
			seeders := 5
			if p.MinSeeders < 5 {
				seeders = 2
			}
			old := withSeeders(releases(20), seeders)
			w, notifier, enq := autoWorker(t, s, &fakeSearcher{})
			w.searcher = funcSearcher(func(_, category string) ([]jackett.Result, error) {
				if name == "category" && category == "" {
					return nil, nil
				}
				return old, nil
			})
			passes(w, 2)
			editTo(t, s, mustFirstID(t, s, 1), autoParams("q", p))
			passes(w, 3)
			wantHashes(t, enq)
			if len(notifier.notifications) != 0 {
				t.Errorf("old releases were announced: %+v", notifier.notifications)
			}
			old = append(old, release(20))
			w.RunOnce()
			wantHashes(t, enq, "h20")
		})
	}
}

func TestOnlyAnotherSearchEmptiesTheBacklog(t *testing.T) {
	for name, tc := range map[string]struct {
		p    Params
		want []string
	}{
		"category":            {Params{MinSeeders: 1, Category: "5000"}, []string{"h00", "h01", "h02"}},
		"fewer seeders":       {Params{MinSeeders: 0}, []string{"h00", "h01", "h02", "h03"}},
		"more seeders, fewer": {Params{MinSeeders: 5}, []string{"h00", "h01", "h02", "h03"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, w, enq, wl := burst(t, 4)
			editTo(t, s, wl.ID, autoParams("q", tc.p))
			passes(w, 3)
			wantHashes(t, enq, tc.want...)
		})
	}
}

func TestEmptyFirstAnswerIsABaseline(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.RunOnce()
	w.searcher = answers(releases(1))
	w.RunOnce()
	wantHashes(t, enq, "h00")
}

// What a baseline failed to record would look new to the next pass.
func TestBaselineWithAFailedRecordIsTakenAgain(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	ddl := func(q string) {
		t.Helper()
		if _, err := s.db.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	ddl(`ALTER TABLE watchlist_seen ADD CONSTRAINT test_refuse CHECK (info_hash <> 'h01')`)
	t.Cleanup(func() {
		_, _ = s.db.ExecContext(context.Background(), `ALTER TABLE watchlist_seen DROP CONSTRAINT IF EXISTS test_refuse`)
	})
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.searcher = answers(releases(3))
	w.RunOnce()
	ddl(`ALTER TABLE watchlist_seen DROP CONSTRAINT test_refuse`)
	passes(w, 2)
	wantHashes(t, enq)
}

// A text PostgreSQL refuses to store must not keep the watch from ever having
// a baseline.
func TestUnstorableTextDoesNotBlockTheBaseline(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	rs := releases(1)
	rs[0].Title = "Q.\x00E00\xff.1080p"
	rs[0].MagnetURI += "&dn=\x00\xff"
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.searcher = answers(rs)
	w.RunOnce()
	w.searcher = answers(append(rs, release(1)))
	w.RunOnce()
	wantHashes(t, enq, "h01")
}

// The edit lands after the pass read the watch and before it checks it in.
func TestPassOnAnEditedWatchLeavesItsBaselineDue(t *testing.T) {
	for name, p := range map[string]Params{
		"query":       {Query: "other", MinSeeders: 2},
		"category":    {Query: "q", Category: "5000", MinSeeders: 2},
		"min seeders": {Query: "q", MinSeeders: 1},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := newTestStore(t)
			mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 2}))
			w, _, enq := autoWorker(t, s, &fakeSearcher{})
			w.RunOnce()
			stale, err := s.Get(ctx, 1, mustFirstID(t, s, 1))
			if err != nil {
				t.Fatal(err)
			}
			p.AutoDownload = true
			editTo(t, s, stale.ID, p)
			searches := 0
			w.searcher = funcSearcher(func(string, string) ([]jackett.Result, error) { searches++; return releases(5), nil })
			w.processOne(ctx, stale)
			if searches != 0 {
				t.Error("searched for a watch that no longer looks like that")
			}
			passes(w, 2)
			wantHashes(t, enq)
		})
	}
}

func TestBacklogIsLimited(t *testing.T) {
	s, w, enq, wl := burst(t, 3)
	notifier := w.notifier.(*recorderNotifier)
	w.searcher = answers(releases(60))
	w.RunOnce()
	if n := len(waiting(t, s, wl.ID)); n > 30 {
		t.Errorf("%d releases wait, want 30 at most", n)
	}
	if last := notifier.notifications[len(notifier.notifications)-1]; !strings.Contains(last.title, "57 new") {
		t.Errorf("notified %q, want every new release", last.title)
	}
	passes(w, 15)
	if n := len(enq.calls); n != 33 {
		t.Errorf("%d releases queued in all, want the first 3 and the 30 that fit", n)
	}
	if hits, err := s.Hits(context.Background(), 1, wl.ID, 100); err != nil || len(hits) != 60 {
		t.Errorf("%d hits, %v; want 60", len(hits), err)
	}
}

func TestBacklogExpires(t *testing.T) {
	for days, want := range map[int]int{29: 5, 31: 3} {
		t.Run(fmt.Sprint(days), func(t *testing.T) {
			s, w, enq, _ := burst(t, 5)
			ctx := context.Background()
			if _, err := s.db.ExecContext(ctx, `UPDATE watchlist_backlog SET found_at=now()-make_interval(days=>?)`, days); err != nil {
				t.Fatal(err)
			}
			w.RunOnce()
			var left int
			if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM watchlist_backlog`).Scan(&left); err != nil {
				t.Fatal(err)
			}
			if len(enq.calls) != want || left != 0 {
				t.Errorf("queued %d, %d still wait; want %d and none", len(enq.calls), left, want)
			}
		})
	}
}

func TestNewHitWhoseEnqueueFailsIsTriedAgain(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.RunOnce()
	w.searcher = answers(releases(1))
	enq.err = errors.New("queue away")
	w.RunOnce()
	wantHashes(t, enq, "h00")
	enq.err = nil
	passes(w, 3)
	wantHashes(t, enq, "h00", "h00")
}

// The watch changes while its search is running: what it no longer wants is
// not queued, neither from this search nor from the backlog.
func TestEditDuringTheSearchDecidesWhatIsQueued(t *testing.T) {
	ctx := context.Background()
	edit := func(p Params) func(*testing.T, *Store, int) {
		return func(t *testing.T, s *Store, id int) { editTo(t, s, id, p) }
	}
	for name, change := range map[string]func(*testing.T, *Store, int){
		"disabled": edit(params("q", "", 1, "")),
		"wider":    edit(autoParams("q", Params{MinSeeders: 0})),
		"query":    edit(autoParams("other", Params{MinSeeders: 1})),
		"category": edit(autoParams("q", Params{MinSeeders: 1, Category: "5000"})),
		"quality":  edit(autoParams("q", Params{MinSeeders: 1, MinResolution: "2160p"})),
		"seeders":  edit(autoParams("q", Params{MinSeeders: 6})),
		"deleted": func(t *testing.T, s *Store, id int) {
			if err := s.Delete(ctx, 1, id); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, w, enq, wl := burst(t, 4)
			w.searcher = funcSearcher(func(string, string) ([]jackett.Result, error) {
				change(t, s, wl.ID)
				return releases(6), nil
			})
			w.RunOnce()
			wantHashes(t, enq, "h00", "h01", "h02")
		})
	}
}

// Releases the queue refuses for good must not use up the tries of the rest.
func TestRefusedReleasesDoNotHoldBackTheOthers(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	enq.refuse = map[string]bool{"h00": true, "h01": true, "h02": true, "h03": true}
	w.RunOnce()
	w.searcher = answers(releases(10))
	passes(w, 4)
	tries := map[string]int{}
	for _, h := range enq.hashes() {
		tries[h]++
	}
	for i := 4; i < 10; i++ {
		if h := release(i).InfoHash; tries[h] != 1 {
			t.Errorf("%s was handed to the queue %d times, want once", h, tries[h])
		}
	}
	if rows := waiting(t, s, mustFirstID(t, s, 1)); len(rows) != 4 {
		t.Errorf("%d releases wait, want the 4 refused ones", len(rows))
	}
}

// A pass gives up on a queue that keeps failing.
func TestFailuresOfAPassAreBounded(t *testing.T) {
	_, w, enq, _ := burst(t, 9)
	enq.err = errors.New("queue away")
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04", "h05")
}

func TestRefusedReleaseIsTriedOnceInAPass(t *testing.T) {
	_, w, enq, _ := burst(t, 4)
	enq.refuse = map[string]bool{"h03": true}
	w.searcher = answers(releases(5))
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04")
}

// What the old category showed was never shown by the new one.
func TestCategoryEditedDuringABaselineRecordsNothing(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	id := mustFirstID(t, s, 1)
	w, _, _ := autoWorker(t, s, &fakeSearcher{})
	w.searcher = funcSearcher(func(string, string) ([]jackett.Result, error) {
		editTo(t, s, id, autoParams("q", Params{MinSeeders: 1, Category: "5000"}))
		return releases(3), nil
	})
	w.RunOnce()
	if hits, err := s.Hits(context.Background(), 1, id, 10); err != nil || len(hits) != 0 {
		t.Errorf("%d hits, %v; want none", len(hits), err)
	}
}

// A torrent its owner already has was not queued by the watch: it takes no
// slot, is not announced as queued and does not wait any longer.
func TestOwnedReleaseIsNotCountedAsQueued(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, notifier, enq := autoWorker(t, s, &fakeSearcher{})
	enq.owned = map[string]bool{"h00": true, "h01": true}
	w.RunOnce()
	w.searcher = answers(releases(1))
	w.RunOnce()
	if body := notifier.notifications[0].body; strings.Contains(body, "queue") {
		t.Errorf("announced as queued: %q", body)
	}
	w.searcher = answers(releases(6))
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03", "h04")
	if body := notifier.notifications[1].body; !strings.Contains(body, "3 in download queue") {
		t.Errorf("notified %q, want the 3 that were queued", body)
	}
	hits, err := s.Hits(context.Background(), 1, mustFirstID(t, s, 1), 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if want := h.InfoHash > "h01" && h.InfoHash < "h05"; h.AutoDownloaded != want {
			t.Errorf("%s shown as auto-downloaded: %t, want %t", h.InfoHash, h.AutoDownloaded, want)
		}
	}
	if rows := waiting(t, s, mustFirstID(t, s, 1)); len(rows) != 1 {
		t.Errorf("%d releases wait, want only the one over the cap", len(rows))
	}
}

// The process dies right after a hit is recorded, before it is queued.
func TestHitRecordedBeforeACrashIsQueuedLater(t *testing.T) {
	s, w, enq, wl := burst(t, 3)
	if isNew, err := s.markSeenForLater(context.Background(), wl, release(3)); err != nil || !isNew {
		t.Fatalf("markSeenForLater = %v, %v", isNew, err)
	}
	w.searcher = answers(releases(4))
	w.RunOnce()
	wantHashes(t, enq, "h00", "h01", "h02", "h03")
}

// Two passes recording at once must not get past the limit together.
func TestBacklogLimitHoldsForConcurrentPasses(t *testing.T) {
	s, _, _, wl := burst(t, 3)
	var wg sync.WaitGroup
	for i := range maxBacklog + 20 {
		wg.Go(func() {
			if _, err := s.markSeenForLater(context.Background(), wl, release(10+i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(waiting(t, s, wl.ID)); n != maxBacklog {
		t.Errorf("%d releases wait, want %d", n, maxBacklog)
	}
}

// The limit is for the current search: leftovers of another one, which an
// older release does not clear, must not fill it.
func TestLeftoversOfAnotherSearchArePurged(t *testing.T) {
	s, w, _, wl := burst(t, 5)
	ctx := context.Background()
	for _, col := range []string{"query", "category"} {
		if _, err := s.db.ExecContext(ctx, `UPDATE watchlist_backlog SET `+col+`='old'`); err != nil {
			t.Fatal(err)
		}
		if rows := waiting(t, s, wl.ID); len(rows) != 0 {
			t.Errorf("a release found under another %s is offered: %+v", col, rows)
		}
		w.drainBacklog(ctx, wl, newAutoPass())
		var left int
		if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM watchlist_backlog`).Scan(&left); err != nil || left != 0 {
			t.Errorf("%s: %d leftovers, %v", col, left, err)
		}
		if _, err := s.markSeenForLater(ctx, wl, release(20+len(col))); err != nil {
			t.Fatal(err)
		}
	}
}

// So must a tracker name not keep a release out of the backlog.
func TestUnstorableTrackerDoesNotLoseTheRelease(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.searcher = answers(nil)
	w.RunOnce()
	r := release(1)
	r.Tracker = "trk\x00"
	w.searcher = answers([]jackett.Result{r})
	w.RunOnce()
	wantHashes(t, enq, "h01")
}

// silentSearcher answers only when its context ends.
type silentSearcher struct{ funcSearcher }

func (silentSearcher) SearchContext(ctx context.Context, _, _ string, _ []string) ([]jackett.Result, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// A Jackett that never answers must leave the pass time to queue what waits.
func TestBacklogDrainsWhileTheSearchHangs(t *testing.T) {
	s := newTestStore(t)
	mustCreate(t, s, 1, autoParams("q", Params{MinSeeders: 1}))
	w, _, enq := autoWorker(t, s, &fakeSearcher{})
	w.searcher = answers(nil)
	w.RunOnce()
	w.searcher = answers(releases(maxAutoPerPass + 1))
	w.RunOnce()
	w.searcher = silentSearcher{}
	w.searchTimeout = 50 * time.Millisecond
	w.RunOnce()
	if len(enq.calls) != maxAutoPerPass+1 {
		t.Fatalf("queued %d releases, want %d", len(enq.calls), maxAutoPerPass+1)
	}
}
