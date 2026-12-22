package transmissionrpc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func hashOf(c byte) string { return strings.Repeat(string(c), 40) }

// removeFixture is an RPC handler over real temp download/cache/shared roots.
type removeFixture struct {
	t                *testing.T
	st               *downloads.Store
	h                *Handler
	dl, data, shared string
}

func newRemoveFixture(t *testing.T) *removeFixture {
	t.Helper()
	base := t.TempDir()
	f := &removeFixture{t: t, st: newTestStore(t),
		dl: filepath.Join(base, "dl"), data: filepath.Join(base, "cache"), shared: filepath.Join(base, "shared")}
	for _, dir := range []string{f.dl, f.data, f.shared} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.h = NewHandler(f.st, nil, nil, f.data, f.dl, f.shared, nil)
	return f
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
