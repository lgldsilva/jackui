package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// cachedTorrent adds a one-file torrent to the offline client, so adding it
// again answers at once.
func cachedTorrent(t *testing.T, e *activeEnv) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "held.mkv")
	if err := os.WriteFile(file, []byte("held"), 0o600); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 1 << 14}
	if err := info.BuildFromFilePath(file); err != nil {
		t.Fatal(err)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw}
	if _, err := e.deps.streamSrv.AddMetainfo(context.Background(), mi); err != nil {
		t.Fatal(err)
	}
	return mi.HashInfoBytes().HexString()
}

// An account that may not add torrents reactivates what it already holds, and
// only that: whatever source it sends is ignored.
func TestActivePolicyReactivatesOnlyHeldTorrents(t *testing.T) {
	e := newActiveEnv(t, func(deps *appDeps) {
		offline, err := streamer.NewOfflineForTesting(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(offline.Close)
		deps.streamSrv = offline
	})
	held := cachedTorrent(t, e)
	if _, err := e.deps.db.ExecContext(t.Context(), `INSERT INTO library(user_id, info_hash, magnet, name) VALUES($1,$2,$3,$4)`,
		e.ids["visita"], held, "magnet:?xt=urn:btih:"+held, "held"); err != nil {
		t.Fatal(err)
	}
	e.activate(t)
	added := func(body string) string {
		var info struct {
			InfoHash string `json:"infoHash"`
		}
		if err := json.Unmarshal([]byte(e.want(t, call{"visita", "POST", "/api/stream/add", body}, 200)), &info); err != nil {
			t.Fatal(err)
		}
		return info.InfoHash
	}
	other := "magnet:?xt=urn:btih:" + e2eOther
	if got := added(`{"magnet":"` + other + `","infoHash":"` + held + `"}`); got != held {
		t.Errorf("added %s, want the held torrent whatever was sent", got)
	}
	if got := added(`{"magnet":"magnet:?xt=urn:btih:` + held + `"}`); got != held {
		t.Errorf("added %s from the magnet alone, want %s", got, held)
	}
	e.want(t, call{"visita", "POST", "/api/stream/add", `{"magnet":"` + other + `","infoHash":"` + e2eOther + `"}`}, 403)
	e.want(t, call{"visita", "POST", "/api/stream/add", `{"magnet":"` + other + `"}`}, 403)
	e.want(t, call{"visita", "POST", "/api/stream/add", `{"magnet":"https://indexer.invalid/x.torrent"}`}, 403)

	// Reactivating in incognito leaves the record alone: flagged incognito it
	// would be deleted later, and with it the right to reactivate.
	e.want(t, call{"visita", "POST", "/api/stream/add?incognito=1", `{"magnet":"magnet:?xt=urn:btih:` + held + `"}`}, 200)
	var incognito int
	if err := e.deps.db.QueryRowContext(t.Context(), `SELECT incognito FROM library WHERE user_id=$1 AND info_hash=$2`,
		e.ids["visita"], held).Scan(&incognito); err != nil || incognito != 0 {
		t.Errorf("incognito = %d, %v, want the held record untouched", incognito, err)
	}

	// Without "play" there is nothing to reactivate for.
	if _, err := e.deps.access.SetOverrides(t.Context(), e.ids["root"], e.ids["visita"], map[string]bool{access.Play: false}, 0); err != nil {
		t.Fatal(err)
	}
	e.want(t, call{"visita", "POST", "/api/stream/add", `{"magnet":"magnet:?xt=urn:btih:` + held + `"}`}, 403)
}
