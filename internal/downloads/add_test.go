package downloads

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

func addReq(files ...int) AddParams {
	p := AddParams{UserID: 1, InfoHash: readdHash, Magnet: "magnet:?xt=urn:btih:" + readdHash, Name: "Pack"}
	for _, i := range files {
		p.Files = append(p.Files, AddFile{Index: i})
	}
	return p
}

func mustAddParams(t *testing.T, s *Store, p AddParams) *AddResult {
	t.Helper()
	res, err := s.Add(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestAddRefusesWhatItCannotHonour(t *testing.T) {
	s := newTestStore(t)
	for name, change := range map[string]func(*AddParams){
		"no hash":           func(p *AddParams) { p.InfoHash = "" },
		"no magnet":         func(p *AddParams) { p.Magnet = "" },
		"no files":          func(p *AddParams) { p.Files = nil },
		"unknown sentinel":  func(p *AddParams) { p.Files[1].Index = -3 },
		"unknown priority":  func(p *AddParams) { p.Priority = "urgent" },
		"paused at the top": func(p *AddParams) { p.Paused, p.QueueTop = true, true },
		"negative limit":    func(p *AddParams) { p.DownLimit = new(int64(-1)) },
		"limit too high":    func(p *AddParams) { p.UpLimit = new(int64(MaxTorrentLimit + 1)) },
	} {
		p := addReq(0, 1)
		change(&p)
		_, err := s.Add(t.Context(), p)
		if _, ok := errors.AsType[InvalidAddError](err); !ok {
			t.Errorf("%s: err = %v, want an InvalidAddError", name, err)
		}
	}
	if all, err := s.ListAll(t.Context()); err != nil || len(all) != 0 {
		t.Fatalf("refused requests left %d rows, %v", len(all), err)
	}
}

// The rows are never visible without the options asked for: another connection
// sees nothing until the transaction ends, and then the final state.
func TestAddIsSeenOnlyInItsFinalState(t *testing.T) {
	s := newTestStore(t)
	p := addReq(0, 1)
	p.Paused, p.Priority, p.Category = true, PriorityHigh, "Movies"
	p.SeedAfter, p.DownLimit = new(true), new(int64(1000))
	p.Then = func(ctx context.Context, _ *dbutil.Tx, row *Download) error {
		if row.FileIndex != 0 {
			t.Errorf("Then got file %d, want the first", row.FileIndex)
		}
		if all, err := s.ListAll(ctx); err != nil || len(all) != 0 {
			t.Errorf("a half-made download is visible: %+v, %v", all, err)
		}
		return nil
	}
	mustAddParams(t, s, p)
	all, err := s.ListAll(t.Context())
	if err != nil || len(all) != 2 {
		t.Fatalf("%d rows, %v", len(all), err)
	}
	for _, d := range all {
		if d.Status != StatusPaused || d.Priority != PriorityHigh || d.Category != "Movies" || !d.SeedAfter {
			t.Errorf("row = %+v", d)
		}
	}
	wantPrefs(t, s, 1, "1000 -")
}

func TestAddUndoesEverythingWhenTheCallerFails(t *testing.T) {
	s := newTestStore(t)
	other := addReq(FileIndexWholeTorrent)
	other.InfoHash = "bb"
	before := mustAddParams(t, s, other).Rows[0]
	boom := errors.New("ledger down")
	p := addReq(0, 1)
	p.QueueTop, p.UpLimit = true, new(int64(5))
	p.Then = func(context.Context, *dbutil.Tx, *Download) error { return boom }
	if _, err := s.Add(t.Context(), p); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	all, err := s.ListAll(t.Context())
	if err != nil || len(all) != 1 || !all[0].QueuedSince.Equal(*before.QueuedSince) {
		t.Fatalf("rows after the failure = %+v, %v", all, err)
	}
	wantPrefs(t, s, 1, "")
}

func TestReaddAppliesOnlyTheOptionsNamed(t *testing.T) {
	for name, tc := range map[string]struct {
		have       string
		change     func(*AddParams)
		wantStatus string
		wantPrio   string
		wantSeed   bool
	}{
		"nothing named":         {StatusQueued, func(*AddParams) {}, StatusQueued, PriorityLow, true},
		"paused, nothing named": {StatusPaused, func(*AddParams) {}, StatusQueued, PriorityLow, true},
		"priority":              {StatusQueued, func(p *AddParams) { p.Priority = PriorityHigh }, StatusQueued, PriorityHigh, true},
		"no seeding":            {StatusQueued, func(p *AddParams) { p.SeedAfter = new(false) }, StatusQueued, PriorityLow, false},
		"pause a waiting one":   {StatusQueued, func(p *AddParams) { p.Paused = true }, StatusPaused, PriorityLow, true},
		"pause a running one":   {StatusDownloading, func(p *AddParams) { p.Paused = true }, StatusPaused, PriorityLow, true},
		"keep it paused":        {StatusPaused, func(p *AddParams) { p.Paused = true }, StatusPaused, PriorityLow, true},
		"pause a failed one":    {StatusFailed, func(p *AddParams) { p.Paused = true }, StatusPaused, PriorityLow, true},
		"a finished one stays": {StatusCompleted, func(p *AddParams) { p.Paused, p.SeedAfter = true, new(false) },
			StatusCompleted, PriorityLow, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			p := addReq(0)
			p.Priority, p.SeedAfter = PriorityLow, new(true)
			row := mustAddParams(t, s, p).Rows[0]
			if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET status=?, error='x' WHERE id=?`, tc.have, row.ID); err != nil {
				t.Fatal(err)
			}
			again := addReq(0)
			tc.change(&again)
			res := mustAddParams(t, s, again)
			got, err := s.Get(t.Context(), 1, row.ID)
			if err != nil || res.Requeued != 1 || res.Created != 0 {
				t.Fatalf("%+v, %v", res, err)
			}
			for where, d := range map[string]*Download{"returned": res.Rows[0], "stored": got} {
				if d.Status != tc.wantStatus || d.Priority != tc.wantPrio || d.SeedAfter != tc.wantSeed {
					t.Errorf("%s: %s %s seed=%t", where, d.Status, d.Priority, d.SeedAfter)
				}
			}
		})
	}
}

// The worker may finish a download between the read and the pause.
func TestReaddDoesNotPauseARowFinishedMeanwhile(t *testing.T) {
	s := newTestStore(t)
	row := mustAddParams(t, s, addReq(0)).Rows[0]
	stale := *row
	stale.Status = StatusDownloading
	if err := s.SetStatus(t.Context(), 1, row.ID, StatusCompleted); err != nil {
		t.Fatal(err)
	}
	if err := readdStatus(t.Context(), s.db, &stale, true); err != nil || stale.Status != StatusDownloading {
		t.Fatalf("status = %s, %v", stale.Status, err)
	}
	if got, err := s.Get(t.Context(), 1, row.ID); err != nil || got.Status != StatusCompleted {
		t.Fatalf("stored = %+v, %v", got, err)
	}
}

func TestOnlyNewFindsATorrentAddedWithoutTheLock(t *testing.T) {
	s := newTestStore(t)
	p := addReq(FileIndexWholeTorrent)
	p.OnlyNew = true
	// An older release inserts the same row between the check and the commit.
	p.Files = append(p.Files, AddFile{Index: FileIndexWholeTorrent})
	if res := mustAddParams(t, s, p); res.Created != 1 || res.Requeued != 1 {
		t.Fatalf("the same file twice: %+v", res)
	}
	if _, err := s.db.ExecContext(t.Context(), `CREATE FUNCTION add_race() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE unique_violation; END $$`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.db.ExecContext(context.Background(), `DROP FUNCTION add_race CASCADE`) })
	if _, err := s.db.ExecContext(t.Context(), `CREATE TRIGGER add_race BEFORE INSERT ON downloads FOR EACH ROW EXECUTE FUNCTION add_race()`); err != nil {
		t.Fatal(err)
	}
	p.InfoHash, p.Files = "cc", WholeTorrent()
	if res := mustAddParams(t, s, p); len(res.Rows) != 0 || res.Created != 0 {
		t.Fatalf("a lost race = %+v", res)
	}
	p.OnlyNew = false
	if _, err := s.Add(t.Context(), p); !isUniqueViolation(err) {
		t.Fatalf("err = %v", err)
	}
}

// queue lists the waiting torrents of everyone in the order they will start.
func queue(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.ListSchedulable(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(rows, func(a, b Download) int {
		if promotionLess(a, b, SchedSettings{}, time.Now()) {
			return -1
		}
		return 1
	})
	var out []string
	for _, d := range rows {
		if len(out) == 0 || out[len(out)-1] != d.InfoHash {
			out = append(out, d.InfoHash)
		}
	}
	return out
}

func TestQueueTopReordersOnlyTheUsersOwnTorrents(t *testing.T) {
	s := newTestStore(t)
	put := func(user int, hash string, change func(*AddParams)) {
		p := addReq(0, 1)
		p.UserID, p.InfoHash = user, hash
		change(&p)
		mustAddParams(t, s, p)
	}
	plain := func(*AddParams) {}
	put(1, "a1", plain)
	put(2, "b1", plain)
	put(1, "a2", plain)
	put(2, "b2", plain)
	put(1, "high", func(p *AddParams) { p.Priority = PriorityHigh })

	put(1, "a3", func(p *AddParams) { p.QueueTop = true })
	if got, want := queue(t, s), []string{"high", "a3", "b1", "a1", "b2", "a2"}; !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	// Asking again for one that waits, after it stalled, moves it as well.
	if _, err := s.db.ExecContext(t.Context(), `UPDATE downloads SET stalls=2 WHERE info_hash='a2'`); err != nil {
		t.Fatal(err)
	}
	put(1, "a2", func(p *AddParams) { p.QueueTop = true })
	if got, want := queue(t, s), []string{"high", "a2", "b1", "a3", "b2", "a1"}; !slices.Equal(got, want) {
		t.Fatalf("queue = %v, want %v", got, want)
	}
	put(3, "alone", func(p *AddParams) { p.QueueTop = true })
	if got := queue(t, s); got[len(got)-1] != "alone" {
		t.Fatalf("the first torrent of another user went before the others: %v", got)
	}
}

func TestQueueTopLeavesTheQueueAloneForARunningTorrent(t *testing.T) {
	s := newTestStore(t)
	waiting := addReq(0)
	waiting.InfoHash = "a1"
	before := mustAddParams(t, s, waiting).Rows[0]
	row := mustAddParams(t, s, addReq(0, 1)).Rows[0] // the other file still waits
	if err := s.SetStatus(t.Context(), 1, row.ID, StatusDownloading); err != nil {
		t.Fatal(err)
	}
	p := addReq(0)
	p.QueueTop = true
	if got := mustAddParams(t, s, p).Rows[0]; got.Status != StatusDownloading {
		t.Fatalf("status = %s", got.Status)
	}
	if after, err := s.Get(t.Context(), 1, before.ID); err != nil || !after.QueuedSince.Equal(*before.QueuedSince) {
		t.Fatalf("the waiting torrent moved: %+v, %v", after, err)
	}
}
