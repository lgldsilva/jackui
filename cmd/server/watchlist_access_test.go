package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/watchfolder"
)

type recordingEnqueuer struct{ calls int }

func (r *recordingEnqueuer) EnqueueMagnet(context.Context, int, string, string, string, string) (bool, error) {
	r.calls++
	return true, nil
}

func TestPolicyEnqueuerAsksBeforeQueueing(t *testing.T) {
	away := errors.New("database away")
	for name, tc := range map[string]struct {
		ok    bool
		err   error
		calls int
	}{
		"allowed": {ok: true, calls: 1},
		"refused": {},
		"unknown": {ok: true, err: away},
	} {
		t.Run(name, func(t *testing.T) {
			next := &recordingEnqueuer{}
			q := policyEnqueuer{next: next, allowed: func(_ context.Context, uid int) (bool, error) {
				if uid != 7 {
					t.Errorf("asked about account %d, want the watchlist's owner", uid)
				}
				return tc.ok, tc.err
			}}
			added, err := q.EnqueueMagnet(t.Context(), 7, "hash", "name", "magnet:?xt=urn:btih:hash", "")
			if next.calls != tc.calls || added != (tc.calls == 1) || (err == nil) != added {
				t.Fatalf("queued %d time(s), err %v", next.calls, err)
			}
			if tc.err != nil && (!errors.Is(err, away) || errors.Is(err, errAutoDownloadRefused)) {
				t.Errorf("an unanswered question must not read as a refusal: %v", err)
			}
			if tc.err == nil && !tc.ok && !errors.Is(err, errAutoDownloadRefused) {
				t.Errorf("refusal reported as %v", err)
			}
		})
	}
}

func TestWatchlistEnqueuerWithoutThePolicy(t *testing.T) {
	deps := &appDeps{}
	if q := watchlistEnqueuer(deps); q != nil {
		t.Fatalf("no downloads queue: got %T, want nothing to enqueue into", q)
	}
	deps.downloadsStore = &downloads.Store{}
	if q := watchlistEnqueuer(deps); q != deps.downloadsStore {
		t.Fatalf("authentication off: got %T, want the queue itself", q)
	}
}

// The watch folder fails a drop whose destination is refused and keeps one
// whose destination could not be checked.
func TestWatchResolveKeepsAnUncheckedDestinationWaiting(t *testing.T) {
	ds := &handlers.DestinationService{Mounts: []config.ExternalMount{{Name: "M", Path: "/mnt/m"}}}
	ok, away := true, error(nil)
	ds.Allowed = func(int, string, string) (bool, error) { return ok, away }
	resolve := watchResolve(ds)
	if base, sub, err := resolve(1, "/mnt/m", "films"); err != nil || base != "/mnt/m" || sub != "films" {
		t.Fatalf("allowed: %q %q %v", base, sub, err)
	}
	ok = false
	if _, _, err := resolve(1, "/mnt/m", ""); err == nil || errors.Is(err, watchfolder.ErrDestinationUnknown) {
		t.Fatalf("refused: %v, want a plain refusal", err)
	}
	away = errors.New("database away")
	if _, _, err := resolve(1, "/mnt/m", ""); !errors.Is(err, watchfolder.ErrDestinationUnknown) {
		t.Fatalf("unanswered: %v, want ErrDestinationUnknown", err)
	}
}

// The watchlist worker gets its queue in one place, and through the policy:
// handing it the downloads store directly would queue for accounts the policy
// refuses, and nothing else would notice.
func TestWatchlistWorkerReachesTheQueueThroughThePolicy(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	wired := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		wired += strings.Count(string(src), "SetEnqueuer(")
		if strings.Contains(string(src), "SetEnqueuer(") && !strings.Contains(string(src), "q := watchlistEnqueuer(deps); q != nil") {
			t.Errorf("%s gives the watchlist worker a queue that did not come from watchlistEnqueuer", name)
		}
	}
	if wired != 1 {
		t.Errorf("SetEnqueuer is called in %d places, want exactly one", wired)
	}
}
