package transmissionrpc

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func rpcTestRow(id int, hash string) []any {
	return []any{id, id, hash, 0, "", 7, "movie", "m", "indexer", "", "completed", 7,
		nil, nil, "", time.Now(), "normal", 0, nil, "", downloads.SourceArr, "", "", "", 0, nil, false, nil, false}
}

func TestRPCRemovalRechecksHashSelection(t *testing.T) {
	hash := hashOf('a')
	// The listing saw a live row. A guarded delete no longer matches it.
	db := dbtest.NewFailRowsDBQueries(t,
		dbtest.QueryResult{Match: "archived_at IS NULL AND NOT keep_seeding AND NOT seed_after"},
		dbtest.QueryResult{Match: "DELETE FROM downloads", Err: errors.New("unconditional delete")},
		dbtest.QueryResult{Rows: [][]any{rpcTestRow(1, hash)}})
	st, err := downloads.New(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{store: st}
	resp := h.methodTorrentRemove(map[string]any{"ids": hash}, rpcIdentity{userID: 1})
	if resp.Result != "success" || db.Execs() == 0 {
		t.Fatalf("hash: %v, execs %d", resp.Result, db.Execs())
	}
	if got := h.methodTorrentRemove(map[string]any{"ids": float64(1)}, rpcIdentity{userID: 1}); !strings.Contains(got.Result, "unconditional delete") {
		t.Errorf("numeric id: %v", got.Result)
	}
}

func TestRPCSharedTrackers(t *testing.T) {
	h := NewHandler(nil, nil, nil, "/data", "/data", "", nil)
	info := &streamer.TorrentInfo{Trackers: []string{"https://secret@tracker.example/secret?x=secret"}}
	for _, user := range []int{1, 2} {
		d := downloads.Download{UserID: user, InfoHash: hashOf('a'), Tracker: "indexer"}
		row := h.buildTorrent(d, info, nil, map[string]bool{"trackers": true, "trackerList": true, "trackerStats": true})
		for _, field := range []string{"trackers", "trackerList", "trackerStats"} {
			b, _ := json.Marshal(row[field])
			if strings.Contains(string(b), "secret") || !strings.Contains(string(b), "https://tracker.example") {
				t.Errorf("user %d: %s = %s", user, field, b)
			}
		}
	}
}

func TestRPCPeerVisibility(t *testing.T) {
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Client().Close()
	tor := livePack(t, &removeFixture{s: s})
	tor.AddPeers([]torrent.PeerInfo{{Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.81"), Port: 4567}}})
	hash := tor.InfoHash().HexString()
	db := dbtest.NewFailRowsDB(t, [][]any{rpcTestRow(1, hash), rpcTestRow(2, hash)}, nil)
	st, err := downloads.New(db.DB)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(st, s, nil, "/data", "/data", "", nil)
	for _, id := range []rpcIdentity{{userID: 1}, {userID: 2, admin: true}} {
		resp := h.methodTorrentGet(map[string]any{"fields": []any{"peers"}}, id)
		raw, _ := json.Marshal(resp.Arguments)
		if strings.Contains(string(raw), "192.0.2.81:4567") != id.admin || !id.admin && !strings.Contains(string(raw), "192.0.2.0/24") {
			t.Errorf("admin=%v: %s", id.admin, raw)
		}
	}
}
