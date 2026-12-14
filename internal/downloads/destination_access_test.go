package downloads

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/ai"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestWorkerDestinationGuardBeforeTorrentStart(t *testing.T) {
	for _, tc := range []struct {
		name      string
		d         Download
		base, sub string
		arr       bool
	}{
		{"custom", Download{DestBase: "/personal", DestSubdir: "season"}, "/personal", "season", false},
		{"arr", Download{Source: SourceArr, Category: "Series"}, "/shared/Series", "", true},
		{"default", Download{Category: "Movies"}, "/home/alice/Movies", "", false},
		{"explicit before arr", Download{Source: SourceArr, DestBase: "/custom"}, "/custom", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.d.UserID = 42
			calls := 0
			w := &Worker{
				downloadDir: "/home", sharedDir: "/shared", resolveUsername: func(int) string { return "alice" },
				settings: func() QueueSettings { return QueueSettings{MaxActive: 1, AutoPromoteArr: true} },
				downloadAllowed: func(_ context.Context, uid int, base, sub string, arr bool) bool {
					calls++
					if uid != 42 || base != tc.base || sub != tc.sub || arr != tc.arr {
						t.Fatalf("wrong target %d %q %q %t", uid, base, sub, arr)
					}
					return false
				},
			}
			// A nil streamer proves rejection happened before opening any storage.
			_, err := w.ensureActiveWithFallback(context.Background(), &tc.d)
			if !errors.Is(err, errDestinationDenied) || calls != 1 {
				t.Fatalf("unexpected result %v, checks=%d", err, calls)
			}
		})
	}
}

func TestWorkerDestinationRevokedBeforeCompletion(t *testing.T) {
	dataDir, base := t.TempDir(), t.TempDir()
	src := filepath.Join(dataDir, "episode.mp4")
	if err := os.WriteFile(src, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	allow := true
	w := &Worker{dataDir: dataDir, downloadAllowed: func(context.Context, int, string, string, bool) bool { return allow }}
	d := Download{UserID: 42, DestBase: base, DestSubdir: "shows"}
	if _, ok := w.authorizedBase(context.Background(), d); !ok {
		t.Fatal("initial access rejected")
	}
	allow = false
	for _, whole := range []bool{false, true} {
		_, err := w.attemptCompletionMove(d, "Show", []string{"episode.mp4"}, whole, nil)
		if !errors.Is(err, errDestinationDenied) {
			t.Fatalf("whole=%t: %v", whole, err)
		}
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("source moved despite revocation")
	}
	if _, err := os.Stat(filepath.Join(base, "shows")); !os.IsNotExist(err) {
		t.Fatal("destination created despite revocation")
	}
}

func TestWorkerGroupGuardPreflightsEveryMember(t *testing.T) {
	rep := Download{ID: 1, UserID: 42, DestBase: "/allowed"}
	denied := Download{ID: 2, UserID: 42, DestBase: "/denied"}
	g := Group{Members: []Download{rep, denied}}
	w := &Worker{downloadAllowed: func(_ context.Context, _ int, base, _ string, _ bool) bool { return base != "/denied" }}
	if w.groupDestinationAllowed(context.Background(), g) {
		t.Fatal("unauthorized sibling accepted")
	}
	err := w.moveGroupFiles(g, "Show", []groupMover{{row: rep}, {row: denied}}, nil)
	if !errors.Is(err, errDestinationDenied) {
		t.Fatalf("expected rejection before first file: %v", err)
	}
}

func TestWorkerCannotFinalizeRevokedFrozenPath(t *testing.T) {
	frozen := t.TempDir()
	if err := os.WriteFile(filepath.Join(frozen, "movie.mkv"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	w := &Worker{downloadDir: t.TempDir(), downloadAllowed: func(_ context.Context, _ int, base, _ string, _ bool) bool { return base != frozen }}
	d := Download{UserID: 42, CompletionDest: frozen}
	if _, ok, refused := w.tryFinalizeBulk(d, "Movie", []string{"movie.mkv"}, false); ok || !refused {
		t.Fatalf("linked file in forbidden directory (ok=%t refused=%t)", ok, refused)
	}
	// Nothing in bulk is "not there", never a refusal: the policy is not asked.
	asked := false
	w.downloadAllowed = func(context.Context, int, string, string, bool) bool { asked = true; return false }
	if _, ok, refused := w.tryFinalizeBulk(d, "Movie", []string{"other.mkv"}, false); ok || refused || asked {
		t.Fatalf("empty destination: ok=%t refused=%t asked=%t", ok, refused, asked)
	}
}

// Once metadata names the torrent, the question includes the folder about to
// be created, split the same way the worker joins it.
func TestWorkerResolvedTargetNamesTheTorrentFolder(t *testing.T) {
	for _, tc := range []struct {
		name      string
		d         Download
		base, sub string
	}{
		{"custom", Download{DestBase: "/personal", DestSubdir: "season"}, "/personal", "season/Show S01_"},
		{"default", Download{Category: "Movies"}, "/home/alice/Movies", "Show S01_"},
		{"unsafe subdir dropped", Download{DestBase: "/personal", DestSubdir: "../x"}, "/personal", "Show S01_"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.d.UserID = 42
			calls := 0
			w := &Worker{
				downloadDir: "/home", resolveUsername: func(int) string { return "alice" },
				downloadAllowed: func(_ context.Context, uid int, base, sub string, arr bool) bool {
					calls++
					if uid != 42 || base != tc.base || sub != tc.sub || arr {
						t.Fatalf("wrong target %d %q %q %t", uid, base, sub, arr)
					}
					return false
				},
			}
			// The name goes through the same sanitizer the storage uses ("/" → "_").
			// Not pending: the refusal is reported without touching the row.
			if w.checkResolvedTarget(context.Background(), tc.d, "Show S01/") || calls != 1 {
				t.Fatalf("refused target accepted, checks=%d", calls)
			}
		})
	}
}

// One refused probe must not push a finished download-to-bulk row into the
// flattening move: that attempt ends refused, and the in-place finalize is
// tried again on the next one.
func TestWorkerFinalizeInPlaceSurvivesOneRefusedCheck(t *testing.T) {
	store := newTestStore(t)
	base := t.TempDir()
	nested := filepath.Join(base, "Show", "Sub", "episode.mp4")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nested, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h", FileIndex: 0, Magnet: "m", Name: "Show", DestBase: base})
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	w := NewWorker(WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: t.TempDir(),
		DownloadAllowed: func(context.Context, int, string, string, bool) bool {
			asked++
			return asked > 1
		}})
	w.moveBackoff = 0
	dst, err := w.attemptCompletionMove(*d, "Show", []string{"Show/Sub/episode.mp4"}, false, nil)
	if err != nil || dst != nested {
		t.Fatalf("got %q, %v; want the file where the storage wrote it", dst, err)
	}
	// Two probes and nothing else: a move would have asked about its own target.
	if asked != 2 {
		t.Fatalf("policy asked %d times, want 2 (the refused attempt must not move)", asked)
	}
}

// A whole-torrent move that fails halfway leaves a half-filled destination.
// The retry must go on moving — taking that folder for a download already in
// place would report the torrent complete without the files still in the cache.
func TestWorkerHalfMovedTorrentIsNotTakenForFinished(t *testing.T) {
	store := newTestStore(t)
	base, cache := t.TempDir(), t.TempDir()
	put := func(rel string) {
		t.Helper()
		p := filepath.Join(cache, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("Pack/a.mkv") // b.mkv is not in the cache yet: the first attempt stops there
	d, err := store.Create(context.Background(), Download{UserID: 1, InfoHash: "h", FileIndex: FileIndexWholeTorrent, Magnet: "m", Name: "Pack", DestBase: base})
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(base, "Pack")
	w := NewWorker(WorkerConfig{Store: store, Streamer: streamer.NewForTesting(), DataDir: cache,
		// Runs before every probe and every move: the missing file shows up
		// only once the first attempt has left the destination half-filled.
		DownloadAllowed: func(context.Context, int, string, string, bool) bool {
			if fileExists(filepath.Join(dest, "a.mkv")) && !fileExists(filepath.Join(dest, "b.mkv")) {
				put("Pack/b.mkv")
			}
			return true
		}})
	w.moveBackoff = 0
	dst, err := w.attemptCompletionMove(*d, "Pack", []string{"Pack/a.mkv", "Pack/b.mkv"}, true, nil)
	if err != nil || dst != dest {
		t.Fatalf("got %q, %v; want %q", dst, err, dest)
	}
	for _, name := range []string{"a.mkv", "b.mkv"} {
		if !fileExists(filepath.Join(dest, name)) {
			t.Errorf("%s was left behind: the torrent was reported complete without it", name)
		}
	}
}

func TestAIRenameCompletedStaysPutWhenRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()
	aiClient := ai.New(config.AIConfig{
		Enabled:   true,
		Providers: map[string]config.AIProvider{"test": {BaseURL: srv.URL}},
		Chain:     []config.AIChainSlot{{Provider: "test", Model: "m"}},
	})
	downloadDir := t.TempDir()
	var asked string
	w := NewWorker(WorkerConfig{Store: newTestStore(t), Streamer: streamer.NewForTesting(), DataDir: t.TempDir(),
		DownloadDir: downloadDir, AIClient: aiClient,
		DownloadAllowed: func(_ context.Context, _ int, base, _ string, _ bool) bool { asked = base; return false }})
	cur := filepath.Join(downloadDir, "Inception", "Inception.2010.1080p.BluRay.x264.mkv")
	if err := os.MkdirAll(filepath.Dir(cur), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cur, []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := w.aiRenameCompleted(Download{ID: 1, UserID: 1}, cur); got != "" {
		t.Fatalf("renamed into a refused destination: %q", got)
	}
	if !fileExists(cur) || asked == "" || asked == cur {
		t.Fatalf("file must stay and the NEW path must be the one judged (asked %q)", asked)
	}
}
