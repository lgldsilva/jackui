package main

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// edge is a second real router over the same database, which relays to this
// one. has says whether a path of the primary also exists on it.
func (e *driveEnv) edge(has bool) *driveEnv {
	e.t.Helper()
	original := boundedfs.Default
	defer func() { boundedfs.Default = original }() // the guard keeps the one it was made with
	boundedfs.Default = boundedfs.NewWith(time.Second, func(p string) (os.FileInfo, error) {
		if !has {
			return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
		}
		return os.Stat(p)
	}, os.Lstat)

	deps := *e.deps
	node := routerDeps(e.t, config.NodeConfig{Role: config.NodeRoleEdge, PrimaryURL: e.activeEnv.url})
	node.cfg.Auth.Enabled = true
	deps.cfg, deps.hlsMgr, deps.publication = node.cfg, node.hlsMgr, nil
	deps.drivePlayback = nil // the copy came with the primary's guard; a node makes its own
	deps.access = access.New(deps.db, deps.localBrowser)
	deps.access.RelayLocal = func(*gin.Context) bool { return true }
	out := *e
	deps.streamSrv = out.streamer(&deps)
	if !has {
		deps.downloadsStore = nil // both nodes of this test share a disk
	}
	srv := httptest.NewServer(setupRouter(&deps))
	e.t.Cleanup(srv.Close)
	out.activeEnv = &activeEnv{deps: &deps, url: srv.URL, ids: e.ids, tokens: e.tokens}
	return &out
}

func TestDriveCopyOnAnEdgeThatHasIt(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	e.activeEnv.url = "http://127.0.0.1:1" // nothing below may need the primary
	n := e.edge(true)
	n.cachePieces()
	n.wantPlays("copy present", map[string]bool{"ana": true, "bia": false, "root": true})
}

// What the edge does not have it relays; the primary refuses there, and cuts
// the relayed response when the access ends.
func TestDriveCopyRelayedByAnEdge(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	n := e.edge(false)
	n.wantPlays("relayed", map[string]bool{"ana": true, "root": true})
	n.wantPlays("after others played", map[string]bool{"bia": false})
	rest := n.long("ana")
	e.revoke("ana")
	time.Sleep(2100 * time.Millisecond)
	if got := rest(); got >= bigSize {
		t.Errorf("ana got all %d bytes through the edge after the revocation", got)
	}
}

// The edge streams the torrent itself, from its own pieces: no copy there, so
// nothing changes, also after an account with a grant played it.
func TestSwarmOnAnEdgeWithoutTheCopy(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	n := e.edge(false)
	n.cachePieces()
	n.wantPlays("own pieces", map[string]bool{"ana": true, "bia": true})
}

// caio downloaded it on the primary: the row in the shared database is enough
// for HLS on an edge that also has the Drive copy.
func TestOwnDownloadPlaysHLSOnTheEdge(t *testing.T) {
	e := newDriveEnv(t)
	e.seed()
	n := e.edge(true)
	n.cachePieces()
	e.sql(`INSERT INTO downloads(user_id, info_hash, file_index, file_path, file_size, name, magnet, status) VALUES($1,$2,$3,'/only/on/the/primary',1,'Pack',$4,'completed')`,
		e.ids["caio"], e.hash, downloads.FileIndexWholeTorrent, e.magnet())
	if _, err := os.Stat("/only/on/the/primary"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("fixture path exists")
	}
	const session = "p1-0123456789abcdef0123456789abcdef"
	n.want(t, call{"caio", http.MethodPost, "/api/stream/playback?action=start&playback=" + session, ""}, 200)
	hls := contentURL(n, "hls", "movie.mkv")
	n.want(t, call{"caio", http.MethodGet, hls + "/index.m3u8?playback=" + session, ""}, 200)
	n.want(t, call{"caio", http.MethodGet, hls + "/seg_00000.ts?playback=" + session, ""}, 200)
	n.want(t, call{"bia", http.MethodGet, hls + "/seg_00000.ts?playback=" + session, ""}, 403)
}
