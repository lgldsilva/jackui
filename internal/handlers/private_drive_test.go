package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// privateDisk is a folder with a private root in it, "privado".
func privateDisk(t *testing.T) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	base := t.TempDir()
	for _, dir := range []string{"privado/ana", "privado/alice", "films"} {
		if err := os.MkdirAll(filepath.Join(base, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	privateroots.Default.Replace([]string{filepath.Join(base, "privado")})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	return base
}

func TestDownloadsNeverLandInPrivateFolders(t *testing.T) {
	base := privateDisk(t)
	ds := &DestinationService{
		Mounts: []config.ExternalMount{
			{Name: "Drive", Path: base},
			{Name: "Google Drive privado", Path: filepath.Join(base, "privado"), UserSubpath: true},
			{Name: "Flat", Path: filepath.Join(base, "privado")},
		},
		ResolveUser: func(int) string { return "alice" },
	}
	for _, dest := range []struct{ base, sub string }{
		{base, "privado"}, {base, "privado/ana"}, {base, "privado/new"}, {filepath.Join(base, "privado/alice"), ""}, {filepath.Join(base, "privado"), "x"},
	} {
		if err := ds.permit(1, dest.base, dest.sub); err == nil {
			t.Errorf("%+v accepted", dest)
		}
	}
	if err := ds.permit(1, base, "films"); err != nil {
		t.Errorf("a common folder: %v", err)
	}
	if got := ds.For(1); len(got) != 1 || got[0].Path != base {
		t.Errorf("offered: %+v", got)
	}
	w := invokeWithAuth(t, DownloadsDestinationBrowse(ds), http.MethodGet, "/api/downloads/dest/browse?base="+base, "", 1)
	if w.Code != 200 || strings.Contains(w.Body.String(), "privado") || !strings.Contains(w.Body.String(), "films") {
		t.Errorf("browse: %d %s", w.Code, w.Body)
	}
	w = invokeWithAuth(t, DownloadsDestinationBrowse(ds), http.MethodGet, "/api/downloads/dest/browse?path=privado&base="+base, "", 1)
	if w.Code == 200 {
		t.Errorf("browse inside: %d %s", w.Code, w.Body)
	}
}

func TestPromotionsNeverReachPrivateFolders(t *testing.T) {
	base := privateDisk(t)
	browse := DownloadsPromoteBrowse(base, nil)
	w := invokeWithAuth(t, browse, http.MethodGet, "/api/promote/browse", "", 1)
	if w.Code != 200 || strings.Contains(w.Body.String(), "privado") || !strings.Contains(w.Body.String(), "films") {
		t.Errorf("browse: %d %s", w.Code, w.Body)
	}
	if w = invokeWithAuth(t, browse, http.MethodGet, "/api/promote/browse?path=privado", "", 1); w.Code != http.StatusForbidden {
		t.Errorf("browse inside: %d %s", w.Code, w.Body)
	}

	store := hgAStore(t)
	d := hgACompletedDownload(t, store, t.TempDir(), "film.mkv")
	o := &promoteOpts{store: store, s: streamer.NewForTesting(), sharedDir: base, id: d.ID, targetSubdir: "privado/ana"}
	if plan, err := promotePreparePlan(o); err == nil {
		t.Errorf("plan = %+v, want a refusal", plan)
	}
	// Queued before the folder became private.
	if err := destinationUsable(&promotePlan{src: d.FilePath, dst: filepath.Join(base, "privado/ana/film.mkv")}); err == nil {
		t.Error("a queued move into a private folder must not run")
	}
	if err := destinationUsable(&promotePlan{src: d.FilePath, dst: filepath.Join(base, "films/film.mkv")}); err != nil {
		t.Errorf("a common folder: %v", err)
	}
}

func TestPublicationAdminPrivateDestination(t *testing.T) {
	r, _ := publicationAdminRouter(t)
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	const base = "/api/publication/drive/destinations"
	for _, body := range []string{
		`{"accountId":"a","logicalId":"library","folderId":"f1","seedPath":"/mnt/gdrive"}`,
		`{"accountId":"a","logicalId":"privado","folderId":"f2","seedPath":"/mnt/gdrive/privado"}`,
	} {
		if code, out := call(t, r, http.MethodPost, base, body); code != http.StatusCreated {
			t.Fatalf("create: %d %s", code, out)
		}
	}
	for _, x := range []struct {
		what, method, path, body string
		want                     int
	}{
		{"private without a path", http.MethodPost, base, `{"accountId":"a","logicalId":"x","folderId":"f3","perUser":true}`, http.StatusBadRequest},
		{"a parent of another", http.MethodPatch, base + "/a/library", `{"perUser":true}`, http.StatusConflict},
		{"turning on", http.MethodPatch, base + "/a/privado", `{"perUser":true}`, http.StatusOK},
		{"clearing the path", http.MethodPatch, base + "/a/privado", `{"seedPath":""}`, http.StatusBadRequest},
	} {
		if code, out := call(t, r, x.method, x.path, x.body); code != x.want && !(x.want == http.StatusOK && code == http.StatusNoContent) {
			t.Errorf("%s: %d %s, want %d", x.what, code, out, x.want)
		}
	}
	if _, out := call(t, r, http.MethodGet, base, ""); strings.Count(out, `"perUser":true`) != 1 {
		t.Errorf("list: %s", out)
	}
}

func TestReservedNamesAreTakenNotAnOutage(t *testing.T) {
	db := dbtest.NewDB(t)
	store, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO publication_user_folders (folder, fold_key, user_id) VALUES ('Removed', 'removed', 987)`); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.POST("/users", CreateUser(store))
	r.POST("/register", Register(store, nil, ""))
	for path, body := range map[string]string{
		"/users":    `{"username":"removed","password":"secret1","role":"user"}`,
		"/register": `{"username":"REMOVED","email":"x@example.com","password":"secret1"}`,
	} {
		if code, out := call(t, r, http.MethodPost, path, body); code != http.StatusConflict {
			t.Errorf("%s: %d %s, want 409", path, code, out)
		}
	}
}

func TestStreamActiveDropsPrivateCopies(t *testing.T) {
	list := []*streamer.TorrentInfo{{InfoHash: "a"}, nil, {InfoHash: "b"}}
	var asked []string
	got := dropPrivateActive(list, func(h []string) map[string]bool { asked = h; return map[string]bool{"a": true} })
	if !slices.Equal(asked, []string{"a", "b"}) || len(got) != 2 || got[1].InfoHash != "b" || list[0].InfoHash != "a" {
		t.Errorf("asked %v, got %v", asked, got)
	}
	if got := dropPrivateActive(list, func([]string) map[string]bool { return nil }); len(got) != 3 {
		t.Errorf("nothing hidden: %v", got)
	}
	r := gin.New()
	user := 0
	r.GET("/active", func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: 7}) },
		StreamActive(streamer.NewForTesting(), func(_ context.Context, id int, _ []string) map[string]bool { user = id; return nil }))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/active", nil))
	if w.Code != 200 || user != 7 {
		t.Errorf("%d, filter asked about user %d", w.Code, user)
	}
}

func TestWithoutPrivateKeepsTheCallersSlice(t *testing.T) {
	base := privateDisk(t)
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if got := httpshared.WithoutPrivate(base, entries); len(got) != 1 || len(entries) != 2 || entries[1].Name() != "privado" {
		t.Errorf("got %v from %v", got, entries)
	}
}

// What an account hid before a folder became private stays hidden, and hides
// nothing else.
func TestHiddenEntriesOverPrivateFolders(t *testing.T) {
	f := newDLHiddenFixture(t)
	base := privateDisk(t)
	f.browser.SetMounts([]config.ExternalMount{{Name: "Drive", Path: base}, {Name: "Flat", Path: filepath.Join(base, "privado")}})
	for mount, path := range map[string]string{"Drive": "privado/x", "Flat": "y"} {
		if err := f.fav.SetLocalPathHidden(t.Context(), f.bob, mount, path, true); err != nil {
			t.Fatal(err)
		}
	}
	got := hiddenLocalPrefixes(t.Context(), f.s, f.browser, f.authSt, f.bob, false)
	slices.Sort(got)
	if want := []string{filepath.Join(base, "privado/x"), filepath.Join(base, "privado/y")}; !slices.Equal(got, want) {
		t.Errorf("prefixes = %q, want %q", got, want)
	}
}
