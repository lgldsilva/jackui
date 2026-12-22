package handlers

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func sortedMoves(tr *transfer.Tracker) []string {
	out := tr.MovingPaths()
	slices.Sort(out)
	return slices.Compact(out)
}

func promoteRouter(d PromoteDeps) *gin.Engine {
	r := gin.New()
	r.POST("/promote", DownloadsPromoteBatch(d))
	r.POST("/:id/promote", DownloadsPromote(d))
	return r
}

func postPromoteJSON(r http.Handler, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
	return w
}

// A promotion holds its source while it is planned, and both ends once queued.
func Test_Promote_RecordsItsPaths(t *testing.T) {
	store, srcDir, shared := hgAStore(t), t.TempDir(), t.TempDir()
	d := hgACompletedDownload(t, store, srcDir, "film.mkv")
	src := filepath.Join(srcDir, "film.mkv")
	for _, mode := range []string{transferModeSerial, transferModeParallel} {
		tr := transfer.New(1)
		o := &promoteOpts{store: store, s: streamer.NewForTesting(), sharedDir: shared, id: d.ID, tracker: tr, concMode: mode,
			targetSubdir: mode, keepSeeding: true}
		plan, err := promotePreparePlan(o)
		if err != nil {
			t.Fatal(err)
		}
		if got := sortedMoves(tr); !slices.Equal(got, []string{src}) {
			t.Errorf("%s: planned paths = %v", mode, got)
		}
		release := blockQueue(t, tr)
		submitPromotePlans(o, tr, []*promotePlan{plan})
		want := []string{src, plan.dst}
		slices.Sort(want)
		if got := sortedMoves(tr); !slices.Equal(got, want) {
			t.Errorf("%s: queued paths = %v, want %v", mode, got, want)
		}
		for _, job := range tr.List(0, true) {
			tr.Cancel(job.ID, 0, true) // leaves the source for the next mode
		}
		release()
		for end := time.Now().Add(5 * time.Second); len(tr.MovingPaths()) > 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: paths left = %v", mode, tr.MovingPaths())
			}
		}
	}
}

func Test_PromoteRefused_HoldsNothing(t *testing.T) {
	store, shared := hgAStore(t), t.TempDir()
	d := hgACompletedDownload(t, store, t.TempDir(), "film.mkv")
	writeFile(t, filepath.Join(shared, "film.mkv"), []byte(theirContent))
	tr := transfer.New()
	if _, err := promotePreparePlan(&promoteOpts{store: store, sharedDir: shared, id: d.ID, tracker: tr}); err == nil {
		t.Fatal("an occupied destination was accepted")
	}
	if got := tr.MovingPaths(); len(got) != 0 {
		t.Errorf("paths left = %v", got)
	}
}

func Test_ReconcilePromote_RecordsItsPaths(t *testing.T) {
	m := newPendingMove(t)
	writeFile(t, m.src, []byte(ourContent))
	tr := transfer.New(1)
	release := blockQueue(t, tr)
	ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting()})
	want := []string{m.src, m.dst}
	slices.Sort(want)
	if got := sortedMoves(tr); !slices.Equal(got, want) {
		t.Errorf("paths = %v, want %v", got, want)
	}
	release()
}

// Without its entry a move could be cut short with nothing left to finish it.
func Test_Promote_DoesNotStartWhenItsIntentCannotBeSaved(t *testing.T) {
	store, srcDir, shared := hgAStore(t), t.TempDir(), t.TempDir()
	d := hgACompletedDownload(t, store, srcDir, "film.mkv")
	db := dbtest.NewDB(t)
	pending, err := transfer.OpenStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	tr := transfer.New()
	r := promoteRouter(PromoteDeps{Store: store, Streamer: streamer.NewForTesting(), SharedDir: shared, Tracker: tr, Pending: pending})
	const reason = "the move could not be recorded"

	if w := postPromoteJSON(r, fmt.Sprintf("/%d/promote", d.ID), `{}`); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), reason) {
		t.Errorf("single = %d %s", w.Code, w.Body)
	}
	w := postPromoteJSON(r, "/promote", fmt.Sprintf(`{"ids":[%d]}`, d.ID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), reason) || !strings.Contains(w.Body.String(), `"promoted":[]`) {
		t.Errorf("batch = %d %s", w.Code, w.Body)
	}
	if len(tr.List(0, true)) != 0 || len(tr.MovingPaths()) != 0 {
		t.Error("a move was started")
	}
	if _, err := os.Stat(filepath.Join(srcDir, "film.mkv")); err != nil {
		t.Error(err)
	}
}

// A half-copied pack whose destination got other content meanwhile: what is left
// at the source stays recorded, and the row never points at the other content.
func Test_RefusedResume_KeepsItsEntry(t *testing.T) {
	m := halfCopied(t)
	foreign := filepath.Join(m.dst, "pending.txt")
	writeFile(t, foreign, []byte("foreign"))
	for range 2 { // every start judges it again
		m.resume(t, true)
		if m.kept(t) != 1 {
			t.Fatal("the entry of a split move was dropped")
		}
	}
	if err := os.RemoveAll(m.src); err != nil {
		t.Fatal(err)
	}
	m.resume(t, true)
	if m.kept(t) != 0 {
		t.Error("nothing is left at the source: the entry must go")
	}
	rows, err := m.store.List(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(rows, func(d downloads.Download) bool { return d.FilePath == m.dst }) {
		t.Error("the download was pointed at a destination it was refused")
	}
}

func Test_RefusedResume_FinishesOnceTheConflictIsGone(t *testing.T) {
	m := halfCopied(t)
	foreign := filepath.Join(m.dst, "pending.txt")
	writeFile(t, foreign, []byte("foreign"))
	m.resume(t, true)
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	m.resume(t, true)
	m.finished(t)
	if m.kept(t) != 0 {
		t.Error("a finished move keeps no entry")
	}
}
