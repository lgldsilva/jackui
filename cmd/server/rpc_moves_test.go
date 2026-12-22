package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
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

// The RPC of the real router knows the moves of the real transfer pool.
func TestRPCRemove_KeepsTheFilesOfARunningMove(t *testing.T) {
	t.Setenv("JACKUI_TRANSMISSION_RPC_ENABLED", "1")
	e := newActiveEnv(t)
	file := filepath.Join(e.deps.cfg.Stream.DownloadDir, "ana", "film.mkv")
	remove := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := e.deps.downloadsStore.Create(t.Context(), downloads.Download{UserID: e.ids["ana"], InfoHash: e2eHeld, Name: "film.mkv", Magnet: "magnet:?xt=urn:btih:" + e2eHeld, FilePath: file})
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
