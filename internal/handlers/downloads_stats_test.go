package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrenttotals"
)

type fakeTotals struct {
	calls int
	asked map[torrenttotals.Asked]torrenttotals.Live
	out   map[torrenttotals.Asked]torrenttotals.Totals
	err   error
}

func (f *fakeTotals) Totals(_ context.Context, live map[torrenttotals.Asked]torrenttotals.Live) (map[torrenttotals.Asked]torrenttotals.Totals, error) {
	f.calls++
	f.asked = live
	return f.out, f.err
}

func getJSON(t *testing.T, h gin.HandlerFunc, route, url string, out any) string {
	t.Helper()
	r := gin.New()
	r.GET(route, h)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", url, w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
	return w.Body.String()
}

func newStatsRow(t *testing.T, store *downloads.Store, hash string, file int) *downloads.Download {
	t.Helper()
	d, err := store.Create(t.Context(), downloads.Download{InfoHash: hash, FileIndex: file, Name: "n", FileSize: 1,
		Magnet: "magnet:?xt=urn:btih:" + hash + "&tr=https%3A%2F%2Ftracker.example%2FSECRET%2Fannounce"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDownloadsList_TorrentStats(t *testing.T) {
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	mc, err := streamer.NewMetadataCache(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	s.SetMetadataCache(mc)
	h, cleanup := s.SeedActiveForTesting("stats", time.Now())
	defer cleanup()
	live, unloaded := h.HexString(), strings.Repeat("c", 40)
	if err := mc.SetHealth(t.Context(), live, 12, 3); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		newStatsRow(t, store, live, i)
	}
	newStatsRow(t, store, unloaded, 0)
	since := time.Now().Add(-time.Hour)
	totals := &fakeTotals{out: map[torrenttotals.Asked]torrenttotals.Totals{{InfoHash: live}: {Downloaded: 5, ActiveSeconds: 60, CountedSince: since}}}

	var rows []map[string]json.RawMessage
	getJSON(t, DownloadsList(store, s, nil, nil, "", totals), "/d", "/d", &rows)
	stats := map[string]map[string]any{}
	for _, row := range rows {
		if raw, ok := row["torrentStats"]; ok {
			hash := strings.Trim(string(row["infoHash"]), `"`)
			if stats[hash] != nil {
				t.Errorf("%s: stats on more than one row", hash)
			}
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			stats[hash] = m
		}
	}
	a := stats[live]
	for key, want := range map[string]any{"totalDownloaded": 5.0, "totalUploaded": 0.0, "activeSeconds": 60.0, "seedingSeconds": 0.0,
		"sessionDownloaded": 0.0, "connectedSeeds": 0.0, "connectedPeers": 0.0, "private": false, "swarmSeeds": 12.0, "swarmPeers": 3.0} {
		if got, ok := a[key]; !ok || got != want {
			t.Errorf("%s = %v (sent %v), want %v: a measured zero is sent", key, got, ok, want)
		}
	}
	for _, key := range []string{"lastActivityAt", "seenCompleteAt", "completedAt"} {
		if _, ok := a[key]; ok {
			t.Errorf("%s is not known and must be absent", key)
		}
	}
	if b := stats[unloaded]; len(b) != 1 || b["addedAt"] == nil {
		t.Errorf("a torrent never seen here = %v, want only addedAt", b)
	}
	if got := totals.asked[torrenttotals.Asked{InfoHash: live}]; got.Handle == nil || totals.asked[torrenttotals.Asked{InfoHash: unloaded}].Handle != nil {
		t.Error("the totals must get the live reading of loaded torrents only")
	}
}

// The cost of the list follows its torrents, not their files: one question for
// all, no per-file snapshot, and an answer that grows by nothing but the rows.
func TestDownloadsList_StatsDoNotGrowWithFiles(t *testing.T) {
	s := streamer.NewForTesting()
	h, cleanup := s.SeedActiveForTesting("big-pack", time.Now())
	defer cleanup()
	list := packRows(h.HexString(), 2000)
	for i := range list {
		list[i].FileSize = 0 // metadata not stored yet: the rates skip such rows
	}
	totals := &fakeTotals{}
	live := enrichETAList(list, s)
	enrichTorrentStats(t.Context(), list, live, s, totals)
	if totals.calls != 1 || len(totals.asked) != 1 {
		t.Errorf("asked %d times for %d torrents, want once for one", totals.calls, len(totals.asked))
	}
	if n := s.FileListBuildsForTesting(); n != 0 {
		t.Errorf("built %d per-file snapshots, want 0", n)
	}
	if list[0].TorrentStats == nil || list[0].TorrentStats.ConnectedSeeds == nil {
		t.Error("a loaded torrent without a stored size still has live stats")
	}
	with := 0
	for _, d := range list {
		if d.TorrentStats != nil {
			with++
		}
	}
	if with != 1 {
		t.Errorf("stats on %d rows, want 1", with)
	}
}

// Each owner's rows of one torrent get what that owner may know: here only the
// first may be told the totals.
func TestTorrentStatsArePerOwner(t *testing.T) {
	hash := strings.Repeat("E", 40)
	list := append(packRows(hash, 2), packRows(hash, 2)...)
	list[2].UserID, list[3].UserID = 7, 7
	totals := &fakeTotals{out: map[torrenttotals.Asked]torrenttotals.Totals{{InfoHash: strings.ToLower(hash)}: {Uploaded: 9}}}
	enrichTorrentStats(t.Context(), list, nil, nil, totals)
	if totals.calls != 1 || len(totals.asked) != 2 {
		t.Errorf("asked %d times about %+v, want once about both owners", totals.calls, totals.asked)
	}
	if st := list[0].TorrentStats; st == nil || st.TotalUploaded == nil || *st.TotalUploaded != 9 {
		t.Errorf("first owner = %+v", st)
	}
	if st := list[2].TorrentStats; st == nil || st.TotalUploaded != nil || st.TotalsSince != nil {
		t.Errorf("second owner = %+v, want no totals", st)
	}
}

func packRows(hash string, n int) []downloads.Download {
	list := make([]downloads.Download, n)
	for i := range list {
		list[i] = downloads.Download{ID: i + 1, InfoHash: hash, FileIndex: i, FileSize: 1, Status: downloads.StatusDownloading}
	}
	return list
}

// Compare ns/op of 1, 200 and 2000 files: only the pass over the rows grows.
func BenchmarkEnrichTorrentStats(b *testing.B) {
	for _, files := range []int{1, 200, 2000} {
		b.Run(fmt.Sprintf("files=%d", files), func(b *testing.B) {
			s := streamer.NewForTesting()
			h, cleanup := s.SeedActiveForTesting("bench", time.Now())
			defer cleanup()
			list := packRows(h.HexString(), files)
			totals := &fakeTotals{}
			b.ReportAllocs()
			for b.Loop() {
				enrichTorrentStats(b.Context(), list, enrichETAList(list, s), s, totals)
			}
		})
	}
}

func TestDownloadsList_StatsAreBestEffort(t *testing.T) {
	store := newDownloadsStore(t)
	newStatsRow(t, store, strings.Repeat("d", 40), 0)
	var rows []downloads.Download
	getJSON(t, DownloadsList(store, nil, nil, nil, "", &fakeTotals{err: errors.New("down")}), "/d", "/d", &rows)
	if st := rows[0].TorrentStats; st == nil || st.AddedAt == nil || st.TotalDownloaded != nil {
		t.Errorf("stats = %+v, want only the row's own times", st)
	}
}
