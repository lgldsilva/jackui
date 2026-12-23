package transmissionrpc

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloadpurge"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	partSuffix = ".part"
	dropWait   = downloadpurge.DropWait
)

func hashOf(c byte) string { return strings.Repeat(string(c), 40) }

// removeFixture is an RPC handler over real temp download/cache/shared roots.
type removeFixture struct {
	t                *testing.T
	st               *downloads.Store
	s                *streamer.Streamer
	pool             *sql.DB
	h                *Handler
	dl, data, shared string
}

func newRemoveFixture(t *testing.T) *removeFixture {
	t.Helper()
	base := t.TempDir()
	pool := dbtest.NewDB(t)
	f := &removeFixture{t: t, pool: pool, st: newTestStore(t),
		dl: filepath.Join(base, "dl"), data: filepath.Join(base, "cache"), shared: filepath.Join(base, "shared")}
	for _, dir := range []string{f.dl, f.data, f.shared} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	s, err := streamer.NewOfflineForTesting(f.data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Client().Close() })
	f.s, f.h = s, NewHandler(f.st, s, nil, f.data, f.dl, f.shared, nil)
	return f
}

// torrent caches the metainfo of a torrent called name whose files all hold
// "payload", one piece each, and returns its info hash. No files: a single-file torrent.
func (f *removeFixture) torrent(name string, files ...string) string {
	f.t.Helper()
	info := metainfo.Info{Name: name, PieceLength: int64(len("payload")), Pieces: pieces(max(1, len(files)))}
	if len(files) == 0 {
		info.Length = int64(len("payload"))
	}
	for _, rel := range files {
		info.Files = append(info.Files, metainfo.FileInfo{Path: strings.Split(rel, "/"), Length: int64(len("payload"))})
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		f.t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: raw}).Write(&buf); err != nil {
		f.t.Fatal(err)
	}
	hash, _, err := f.s.ImportTorrentBytes(buf.Bytes())
	if err != nil {
		f.t.Fatal(err)
	}
	return hash
}

// film caches the metainfo of a torrent of one file, told apart by c.
func (f *removeFixture) film(c byte) string {
	f.t.Helper()
	return f.torrent("film-" + string(c) + ".mkv")
}

func pieces(n int) []byte {
	sum := sha1.Sum([]byte("payload")) //nolint:gosec // BitTorrent v1
	return bytes.Repeat(sum[:], n)
}

// start opens the torrent in the live client, as a download the worker runs.
func (f *removeFixture) start(hash string) {
	f.t.Helper()
	h, err := f.s.EnsureActive(context.Background(), "magnet:?xt=urn:btih:"+hash)
	if err != nil {
		f.t.Fatal(err)
	}
	tor, _ := f.s.Client().Torrent(h)
	f.s.RegisterDownload(tor.Name())
}

func (f *removeFixture) isActive(hash string) bool {
	return f.s.IsActive(metainfo.NewHashFromHex(hash))
}

// file writes a payload under the download root and returns its path.
func (f *removeFixture) file(rel string) string { return f.fileAt(filepath.Join(f.dl, rel)) }

func (f *removeFixture) fileAt(p string) string {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("payload"), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return p
}

// row stores d as a completed download.
func (f *removeFixture) row(d downloads.Download) *downloads.Download {
	f.t.Helper()
	ctx := context.Background()
	d.Magnet = "magnet:?xt=urn:btih:" + d.InfoHash
	got, err := f.st.Create(ctx, d)
	if err == nil {
		err = f.st.SetStatus(ctx, got.UserID, got.ID, downloads.StatusCompleted)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

// call posts a request and fails on anything but success.
func (f *removeFixture) call(method string, ident rpcIdentity, args map[string]interface{}) rpcResponse {
	f.t.Helper()
	resp := f.h.dispatch(rpcRequest{Method: method, Arguments: args}, ident)
	if resp.Result != "success" {
		f.t.Fatalf("%s: %q", method, resp.Result)
	}
	return resp
}

// removeAs runs torrent-remove with delete-local-data for the raw ids.
func (f *removeFixture) removeAs(ident rpcIdentity, ids interface{}) rpcResponse {
	return f.h.dispatch(rpcRequest{Method: "torrent-remove", Arguments: map[string]interface{}{
		"ids": ids, "delete-local-data": true,
	}}, ident)
}

func (f *removeFixture) remove(ids ...int) {
	f.t.Helper()
	raw := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		raw = append(raw, float64(id))
	}
	if resp := f.removeAs(sysIdent, raw); resp.Result != "success" {
		f.t.Fatalf("torrent-remove: %q", resp.Result)
	}
	for _, id := range ids {
		if f.hasRow(id) {
			f.t.Fatalf("row %d survived torrent-remove", id)
		}
	}
}

func (f *removeFixture) hasRowAt(path string) bool {
	f.t.Helper()
	all, err := f.st.ListAll(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return slices.ContainsFunc(all, func(d downloads.Download) bool { return d.FilePath == path })
}

func (f *removeFixture) hasRow(id int) bool {
	f.t.Helper()
	all, err := f.st.ListAll(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	for _, d := range all {
		if d.ID == id {
			return true
		}
	}
	return false
}

func (f *removeFixture) wantKept(paths ...string) {
	f.t.Helper()
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			f.t.Errorf("%q must survive: %v", p, err)
		}
	}
}

func (f *removeFixture) wantGone(paths ...string) {
	f.t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			f.t.Errorf("%q must be deleted (err=%v)", p, err)
		}
	}
}

// unfinished stores d as a row still in state, its destination frozen by the
// worker at dest.
func (f *removeFixture) unfinished(d downloads.Download, state, dest string) *downloads.Download {
	f.t.Helper()
	got := f.row(d)
	ctx := context.Background()
	err := f.st.SetCompletionDest(ctx, got.UserID, got.ID, dest)
	if err == nil {
		err = f.st.SetStatus(ctx, got.UserID, got.ID, downloads.StatusDownloading)
	}
	if err == nil && state != downloads.StatusDownloading {
		err = f.st.SetStatus(ctx, got.UserID, got.ID, state)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *removeFixture) symlink(to, at string) string {
	f.t.Helper()
	if err := os.Symlink(to, at); err != nil {
		f.t.Fatal(err)
	}
	return at
}

// linked stores a deduplicated row of user 2 pointing at path.
func (f *removeFixture) linked(hash, path string) *downloads.Download {
	f.t.Helper()
	d, err := f.st.CreateLinked(context.Background(), downloads.Download{UserID: 2, InfoHash: hash, Magnet: "m"}, path, 7)
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *removeFixture) exec(queries ...string) {
	f.t.Helper()
	for _, q := range queries {
		if _, err := f.pool.ExecContext(context.Background(), q); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *removeFixture) deleteRow(d *downloads.Download) {
	f.t.Helper()
	if err := f.st.Delete(context.Background(), d.UserID, d.ID); err != nil {
		f.t.Fatal(err)
	}
}
