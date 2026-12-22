package transmissionrpc

import (
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// The worker polls the queue: a torrent added paused must not be waiting there
// for a moment first, so its row is written once, already as asked.
func TestTorrentAddWritesTheFinalStateAtOnce(t *testing.T) {
	st := newTestStore(t)
	pool := dbtest.NewDB(t)
	for _, q := range []string{
		`CREATE FUNCTION rpc_add_once() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'the row was changed after it was added'; END $$`,
		`CREATE TRIGGER rpc_add_once BEFORE UPDATE ON downloads FOR EACH ROW EXECUTE FUNCTION rpc_add_once()`,
	} {
		if _, err := pool.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		cleaner := dbtest.NewDB(t)
		_, _ = cleaner.Exec(`DROP FUNCTION rpc_add_once CASCADE`)
	})
	h := NewHandler(st, nil, nil, "/data", "/data", "", nil)
	for priority, want := range map[float64]string{
		-1: downloads.PriorityLow, 0: downloads.PriorityNormal, 1: downloads.PriorityHigh, 7: downloads.PriorityNormal,
	} {
		hash := strings.Repeat("a", 39) + string(rune('b'+int(priority)))
		resp := h.methodTorrentAdd(map[string]interface{}{
			"filename": "magnet:?xt=urn:btih:" + hash, "paused": true, "bandwidth-priority": priority, "labels": []interface{}{"tv"},
		}, 1)
		if resp.Result != "success" {
			t.Fatalf("torrent-add: %q", resp.Result)
		}
		got, err := st.GetByKey(t.Context(), 1, hash, downloads.FileIndexWholeTorrent)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != downloads.StatusPaused || got.Priority != want || got.Category != "tv" || got.Source != downloads.SourceArr {
			t.Errorf("priority %v: row = %+v", priority, got)
		}
	}
}
