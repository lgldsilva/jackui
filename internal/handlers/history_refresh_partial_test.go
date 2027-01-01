package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/jackett"
)

func TestHistoryRefreshAsksTheSourceOfTheRow(t *testing.T) {
	for _, tc := range []struct {
		name, tracker, good string
		status, seeders     int
	}{
		{"its source answers", "Good One", `{"Results":[{"Title":"Dune 2021 Renamed","InfoHash":"cccccccccccccccccccccccccccccccccccccccc","Seeders":42,"Peers":50}]}`, http.StatusOK, 42},
		{"its source no longer has it", "Good One", `{"Results":[]}`, http.StatusOK, 0},
		{"its source is broken", "Broken One", `{"Results":[]}`, http.StatusBadGateway, 7},
		{"unknown source, found elsewhere", "Removed", `{"Results":[{"Title":"Dune 2021 Renamed","InfoHash":"cccccccccccccccccccccccccccccccccccccccc","Seeders":42,"Peers":50}]}`, http.StatusOK, 42},
		{"unknown source, dead elsewhere", "Removed", `{"Results":[{"Title":"Dune 2021","InfoHash":"cccccccccccccccccccccccccccccccccccccccc","Seeders":0,"Peers":0}]}`, http.StatusBadGateway, 7},
		{"unknown source, not found", "Removed", `{"Results":[]}`, http.StatusBadGateway, 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Query().Get("t") == "indexers":
					_, _ = fmt.Fprint(w, `<indexers><indexer id="bad" configured="true"><title>Broken One</title></indexer><indexer id="good" configured="true"><title>Good One</title></indexer></indexers>`)
				case strings.Contains(r.URL.Path, "/indexers/good/"):
					_, _ = fmt.Fprint(w, tc.good)
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Cleanup(srv.Close)
			store := hgFHistory(t)
			id := hgFSeedRow(t, store, "dune", jackett.Result{Title: "Dune 2021", Tracker: tc.tracker, InfoHash: strings.Repeat("c", 40), Seeders: 7})
			c, w := hgFCtx(t, "POST", "/api/history/x/refresh")
			c.Params = gin.Params{{Key: "id", Value: itoaHGF(id)}}
			historyRefreshHandler(c, store, jackett.New(srv.URL, "key"), newRefreshCache())
			row, err := store.GetResult(t.Context(), id, 1, true)
			if w.Code != tc.status || err != nil || row.Seeders != tc.seeders {
				t.Fatalf("status %d, seeders %d, err %v; want %d and %d: %s", w.Code, row.Seeders, err, tc.status, tc.seeders, w.Body)
			}
		})
	}
}
