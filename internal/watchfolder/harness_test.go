package watchfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

type notice struct{ title, body, url string }

type recorder struct {
	mu      sync.Mutex
	notices []notice
	saved   []string
	saveErr error
}

func (r *recorder) NotifyUserAt(_ context.Context, _ int, title, body, url string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notices = append(r.notices, notice{title, body, url})
	return nil
}

func (r *recorder) SaveMetainfo(mi *metainfo.MetaInfo) error {
	if r.saveErr != nil {
		return r.saveErr
	}
	r.saved = append(r.saved, mi.HashInfoBytes().HexString())
	return nil
}

type driveCall struct {
	user int64
	req  publicationrequest.DirectBatchRequest
	seed bool
}

type env struct {
	t     *testing.T
	dir   string // torrents/
	w     *Worker
	store *downloads.Store
	rec   *recorder
	led   *Ledger
	drive []driveCall
	// driveResult answers the next Drive call.
	driveResult func(r publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error)
	now         time.Time
}

func newEnv(t *testing.T, mutate ...func(*Config)) *env {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1)
	store, err := downloads.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: filepath.Join(t.TempDir(), "torrents"), store: store, rec: &recorder{}, led: NewLedger(pool),
		now: time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)}
	for _, d := range []string{"homelab", "drive"} {
		if err := os.MkdirAll(filepath.Join(e.dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.driveResult = func(r publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		return publicationrequest.BatchProgress{Total: 2, Done: 2, Created: 2}, nil
	}
	cfg := Config{Root: e.dir, Owner: func(context.Context) (int, error) { return 1, nil }, Ledger: e.led, Lock: NewPGLock(pool),
		Downloads: store, Metainfo: e.rec, Notify: e.rec, TrackerAllowed: allowAll, Now: func() time.Time { return e.now },
		Aliases: map[string]Alias{
			"homelab": {Name: "homelab", Kind: config.WatchKindLocal, Base: "/media", Subdir: "Incoming"},
			"drive":   {Name: "drive", Kind: config.WatchKindDrive, Account: "acct", Logical: "library", Node: "edge-1"},
		},
		Drive: func(_ context.Context, user int64, r publicationrequest.DirectBatchRequest, seed bool) (publicationrequest.BatchProgress, error) {
			e.drive = append(e.drive, driveCall{user, r, seed})
			return e.driveResult(r)
		}}
	for _, m := range mutate {
		m(&cfg)
	}
	w, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.w = w
	return e
}

func (e *env) drop(rel string, data []byte) {
	e.t.Helper()
	writeFile(e.t, filepath.Join(e.dir, rel), data)
}

// settle runs two scans: the first sees the file, the second claims it.
func (e *env) settle() {
	e.w.Scan(context.Background())
	e.w.Scan(context.Background())
}

func (e *env) exists(rel string) bool {
	_, err := os.Lstat(filepath.Join(e.dir, rel))
	return err == nil
}

func (e *env) today() string { return "_done/" + e.now.Format(time.DateOnly) }

func (e *env) rows() []downloads.Download {
	e.t.Helper()
	rows, err := e.store.ListFilteredAll(context.Background(), downloads.ListFilter{})
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func (e *env) processing() []string {
	var out []string
	_ = filepath.Walk(filepath.Join(e.dir, dirProcessing), func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (e *env) lastNotice() notice {
	e.t.Helper()
	if len(e.rec.notices) == 0 {
		e.t.Fatal("no notification")
	}
	n := e.rec.notices[len(e.rec.notices)-1]
	for _, s := range []string{n.title, n.body} {
		if strings.Contains(s, "magnet:") || strings.Contains(s, "announce") || strings.Contains(s, "passkey") {
			e.t.Fatalf("notification leaks a source: %+v", n)
		}
	}
	return n
}

var errBoom = errors.New("boom")
