package main

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // BitTorrent v1
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// rpc posts one Transmission request as an *arr does, handshake included.
func (e *activeEnv) rpc(t *testing.T, user, body string) string {
	t.Helper()
	session := ""
	for range 2 {
		req, err := http.NewRequestWithContext(t.Context(), "POST", e.url+"/transmission/rpc", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth(user, "pw-123456789")
		req.Header.Set("X-Transmission-Session-Id", session)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return string(raw)
		}
		session = resp.Header.Get("X-Transmission-Session-Id")
	}
	t.Fatal("no session")
	return ""
}

// cacheFilm caches the metainfo of a torrent of one file holding "payload".
func (e *activeEnv) cacheFilm(t *testing.T, name string) string {
	t.Helper()
	sum := sha1.Sum([]byte("payload")) //nolint:gosec // BitTorrent v1
	raw, err := bencode.Marshal(metainfo.Info{Name: name, Length: 7, PieceLength: 7, Pieces: sum[:]})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: raw}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	hash, _, err := e.deps.streamSrv.ImportTorrentBytes(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// The RPC of the real router knows the moves of the real transfer pool.
func TestRPCRemove_KeepsTheFilesOfARunningMove(t *testing.T) {
	t.Setenv("JACKUI_TRANSMISSION_RPC_ENABLED", "1")
	srv, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	e := newActiveEnv(t, func(deps *appDeps) { deps.streamSrv = srv })
	file := filepath.Join(e.deps.cfg.Stream.DownloadDir, "ana", "film.mkv")
	hash := e.cacheFilm(t, "film.mkv")
	remove := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := e.deps.downloadsStore.Create(t.Context(), downloads.Download{UserID: e.ids["ana"], InfoHash: hash, Name: "film.mkv", Magnet: "magnet:?xt=urn:btih:" + hash, FilePath: file})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.deps.downloadsStore.SetStatus(t.Context(), e.ids["ana"], d.ID, downloads.StatusCompleted); err != nil {
			t.Fatal(err)
		}
		if got := e.rpc(t, "ana", fmt.Sprintf(`{"method":"torrent-remove","arguments":{"ids":[%d],"delete-local-data":true}}`, d.ID)); !strings.Contains(got, `"success"`) {
			t.Fatal(got)
		}
	}
	job := e.deps.transferTracker.StartFor(e.ids["root"], "film.mkv", "local-move", 1, 7, file, "/elsewhere/film.mkv")
	remove()
	if _, err := os.Stat(file); err != nil {
		t.Errorf("a file still being moved was deleted: %v", err)
	}
	job.Done()
	remove()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the file must go once nothing moves it (%v)", err)
	}
}
