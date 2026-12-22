package downloads

import (
	"context"
	"path/filepath"
	"testing"
)

const readdHash = "aabbccddeeff00112233445566778899aabbccdd"

func readdRow(idx int, category, tracker string) Download {
	return Download{UserID: 1, InfoHash: readdHash, FileIndex: idx, Name: "x",
		Magnet: "magnet:?xt=urn:btih:" + readdHash, Category: category, Tracker: tracker}
}

func mustAdd(t *testing.T, s *Store, d Download) *Download {
	t.Helper()
	row, err := s.Create(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

// wantStored checks both what the call returned and what the database holds.
func wantStored(t *testing.T, s *Store, row *Download, category, tracker string) {
	t.Helper()
	got, err := s.Get(context.Background(), row.UserID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	for where, d := range map[string]*Download{"returned": row, "stored": got} {
		if d.Category != category || d.Tracker != tracker {
			t.Errorf("%s category=%q tracker=%q, want %q and %q", where, d.Category, d.Tracker, category, tracker)
		}
	}
}

func TestReaddKeepsWhatTheRequestLeavesOut(t *testing.T) {
	for name, tc := range map[string]struct {
		category, tracker         string // of the second request
		wantCategory, wantTracker string
	}{
		"nothing sent":       {wantCategory: "Movies", wantTracker: "trk"},
		"only the tracker":   {tracker: "other", wantCategory: "Movies", wantTracker: "other"},
		"only the category":  {category: "TV", wantCategory: "TV", wantTracker: "trk"},
		"both sent, new win": {category: "TV", tracker: "other", wantCategory: "TV", wantTracker: "other"},
	} {
		for _, idx := range []int{0, FileIndexAuto, FileIndexWholeTorrent} {
			t.Run(name, func(t *testing.T) {
				s := newTestStore(t)
				first := mustAdd(t, s, readdRow(idx, "Movies", "trk"))
				again := mustAdd(t, s, readdRow(idx, tc.category, tc.tracker))
				if again.ID != first.ID {
					t.Fatalf("re-add made row %d, want the existing %d", again.ID, first.ID)
				}
				wantStored(t, s, again, tc.wantCategory, tc.wantTracker)
			})
		}
	}
}

// Another selection of the same torrent is a new row: without a category it
// would be filed away from the files its owner already has.
func TestReaddOtherSelectionInheritsTheCategory(t *testing.T) {
	s := newTestStore(t)
	mustAdd(t, s, readdRow(FileIndexWholeTorrent, "Movies", ""))
	wantStored(t, s, mustAdd(t, s, readdRow(3, "", "trk")), "Movies", "trk")
	wantStored(t, s, mustAdd(t, s, readdRow(4, "TV", "")), "TV", "")

	stranger := readdRow(3, "", "")
	stranger.UserID = 2
	wantStored(t, s, mustAdd(t, s, stranger), "", "")
	unrelated := readdRow(3, "", "")
	unrelated.InfoHash = "00" + readdHash[2:]
	wantStored(t, s, mustAdd(t, s, unrelated), "", "")
}

func TestBatchReaddKeepsTheCategory(t *testing.T) {
	s := newTestStore(t)
	mustAdd(t, s, readdRow(0, "Movies", ""))
	res, err := s.BatchCreate(context.Background(), []Download{readdRow(0, "", "trk"), readdRow(1, "", "trk")})
	if err != nil || res.Created != 1 || res.Requeued != 1 {
		t.Fatalf("batch: %+v, %v", res, err)
	}
	for _, row := range res.Rows {
		wantStored(t, s, row, "Movies", "trk")
	}
}

// The shared folder of an *arr download is named after its category, so losing
// it on a re-add delivered the release where the *arr does not look.
func TestReaddedArrDownloadKeepsItsPromoteFolder(t *testing.T) {
	s := newTestStore(t)
	arr := readdRow(FileIndexWholeTorrent, "tv-sonarr", "")
	arr.Source = SourceArr
	mustAdd(t, s, arr)
	again := mustAdd(t, s, readdRow(FileIndexWholeTorrent, "", "trk"))
	on := func() QueueSettings { return QueueSettings{MaxActive: 3, AutoPromoteArr: true} }
	w := &Worker{downloadDir: "/dl", sharedDir: "/shared", settings: on}
	if got, want := w.completionBaseDir(*again), filepath.Join("/shared", "tv-sonarr"); got != want {
		t.Fatalf("completes into %q, want %q", got, want)
	}
}

// The category of an *arr row is the *arr's own label and names a shared
// folder; that of any other row is a folder of its owner.
func TestCategoryIsNotInheritedAcrossTheArr(t *testing.T) {
	for name, tc := range map[string]struct{ have, add, want string }{
		"arr from web":             {"", SourceArr, ""},
		"web from arr":             {SourceArr, "", ""},
		"arr from arr":             {SourceArr, SourceArr, "Movies"},
		"web from watchlist":       {SourceWatchlist, "", "Movies"},
		"arr from watchlist":       {SourceWatchlist, SourceArr, ""},
		"watchlist from watchlist": {SourceWatchlist, SourceWatchlist, "Movies"},
		"watchlist from web":       {"", SourceWatchlist, "Movies"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			have, add := readdRow(0, "Movies", ""), readdRow(1, "", "")
			have.Source, add.Source = tc.have, tc.add
			mustAdd(t, s, have)
			wantStored(t, s, mustAdd(t, s, add), tc.want, "")
		})
	}
}

// Sonarr/Radarr asking for a torrent a watchlist queued first must get an *arr
// download: its folder and its untouched file names. Once the download has a
// destination it stays its owner's, who would otherwise lose the files to the
// *arr's cleanup.
func TestArrTakesOverAWaitingWatchlistRow(t *testing.T) {
	for name, tc := range map[string]struct {
		have, dest, status, want string
	}{
		"waiting":           {SourceWatchlist, "", StatusQueued, SourceArr},
		"failed":            {SourceWatchlist, "", StatusFailed, SourceArr},
		"already started":   {SourceWatchlist, "/dl/Movies", StatusDownloading, SourceWatchlist},
		"already completed": {SourceWatchlist, "", StatusCompleted, SourceWatchlist},
		"added by the user": {"", "", StatusQueued, ""},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := newTestStore(t)
			have := readdRow(FileIndexWholeTorrent, "Movies", "")
			have.Source = tc.have
			row := mustAdd(t, s, have)
			if _, err := s.db.ExecContext(ctx, `UPDATE downloads SET completion_dest=?, status=? WHERE id=?`, tc.dest, tc.status, row.ID); err != nil {
				t.Fatal(err)
			}
			add := readdRow(FileIndexWholeTorrent, "", "")
			add.Source = SourceArr
			again := mustAdd(t, s, add)
			got, err := s.Get(ctx, 1, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			if again.ID != row.ID || again.Source != tc.want || got.Source != tc.want {
				t.Fatalf("row %d source: returned %q, stored %q; want row %d with %q", again.ID, again.Source, got.Source, row.ID, tc.want)
			}
			// The watchlist's category is a folder of its owner, not an *arr label.
			category := "Movies"
			if tc.want == SourceArr {
				category = ""
			}
			wantStored(t, s, again, category, "")
		})
	}
}
