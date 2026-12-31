package downloads

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/jackett"
)

// Jackett's search over all indexers fails as a whole when one is broken; the
// alternatives the others hold must still be found.
func TestDiscoverSourcesSurvivesABrokenIndexer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Query().Get("t") == "indexers":
			_, _ = fmt.Fprint(w, `<indexers><indexer id="bad" configured="true"/><indexer id="good" configured="true"/></indexers>`)
		case strings.Contains(r.URL.Path, "/indexers/good/"):
			_, _ = fmt.Fprint(w, `{"Results":[{"Title":"Show S01E01 1080p WEB","InfoHash":"`+strings.Repeat("a", 40)+`","MagnetUri":"magnet:?xt=urn:btih:`+strings.Repeat("a", 40)+`","Size":1020000000,"Seeders":30}]}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(srv.Close)
	store := newTestStore(t)
	d, _ := store.Create(context.Background(), Download{UserID: 1, InfoHash: "orig", FileIndex: 0, Magnet: "magnet:orig", Name: "Show S01E01 1080p", FileSize: 1_000_000_000})
	w := newRotationWorker(t, store, jackett.New(srv.URL, "test"))
	full, _ := store.Get(context.Background(), 1, d.ID)
	w.discoverSources(*full)
	if list, _ := store.ListSources(context.Background(), d.ID); len(list) != 1 || list[0].InfoHash != strings.Repeat("a", 40) {
		t.Fatalf("got %+v, want the alternative of the healthy indexer", list)
	}
}
