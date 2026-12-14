package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

func destinationServiceForTest() *DestinationService {
	return &DestinationService{
		Mounts: []config.ExternalMount{
			{Name: "Library", Path: "/mnt/library"},
			{Name: "Private", Path: "/mnt/private", UserSubpath: true},
			{Name: "Hidden", Path: "/mnt/hidden", AllowedUsers: []string{"alice"}},
		},
		Promote:   []httpshared.PromoteDest{{Name: "Promote", Path: "/mnt/promote"}},
		SharedDir: "/mnt/shared",
		ResolveUser: func(userID int) string {
			if userID == 1 {
				return "alice"
			}
			return ""
		},
	}
}

func invokeWithAuth(t *testing.T, h gin.HandlerFunc, method, path, body string, userID int) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Set("auth.claims", &auth.Claims{UserID: userID, Username: "alice"})
	h(c)
	return w
}

func TestDownloadsDestinations(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ds := destinationServiceForTest()

	w := invokeWithAuth(t, DownloadsDestinations(ds), http.MethodGet, "/api/downloads/destinations", "", 1)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Library") {
		t.Errorf("expected Library destination, got %s", w.Body.String())
	}
}

func TestDownloadsDestinationBrowse_InvalidBase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ds := destinationServiceForTest()

	w := invokeWithAuth(t, DownloadsDestinationBrowse(ds), http.MethodGet, "/api/downloads/dest/browse?base=/nope", "", 1)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestDownloadsDestinationBrowse_InvalidPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ds := destinationServiceForTest()

	w := invokeWithAuth(t, DownloadsDestinationBrowse(ds), http.MethodGet, "/api/downloads/dest/browse?base=/mnt/library&path=../escape", "", 1)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestDestinationServiceFor(t *testing.T) {
	ds := destinationServiceForTest()

	// alice sees all mounts (Private resolves to /mnt/private/alice)
	got := ds.For(1)
	names := map[string]string{}
	for _, d := range got {
		names[d.Name] = d.Path
	}
	if names["Library"] != "/mnt/library" {
		t.Errorf("Library = %q", names["Library"])
	}
	if names["Private"] != "/mnt/private/alice" {
		t.Errorf("Private = %q", names["Private"])
	}
	if names["Hidden"] != "/mnt/hidden" {
		t.Errorf("Hidden = %q", names["Hidden"])
	}
	if names["Promote"] != "/mnt/promote" {
		t.Errorf("Promote = %q", names["Promote"])
	}

	// unknown user sees only public mounts
	got2 := ds.For(999)
	for _, d := range got2 {
		if d.Name == "Hidden" {
			t.Error("Hidden mount must not be visible to unknown user")
		}
		if d.Name == "Private" && d.Path == "/mnt/private/alice" {
			t.Error("Private mount must not resolve alice for unknown user")
		}
	}
}

func TestDestinationServiceResolve(t *testing.T) {
	ds := destinationServiceForTest()

	// Empty base is valid.
	base, sub, err := ds.Resolve(1, "", "")
	if err != nil || base != "" || sub != "" {
		t.Fatalf("empty base: (%q,%q,%v)", base, sub, err)
	}

	// Valid base returns canonical path.
	base, sub, err = ds.Resolve(1, "/mnt/library", "movies")
	if err != nil || base != "/mnt/library" || sub != "movies" {
		t.Fatalf("valid base: (%q,%q,%v)", base, sub, err)
	}

	// Invalid base is rejected.
	_, _, err = ds.Resolve(1, "/etc", "")
	if err == nil {
		t.Fatal("expected error for invalid base")
	}

	// Traversal subdir is rejected.
	_, _, err = ds.Resolve(1, "/mnt/library", "../escape")
	if err == nil {
		t.Fatal("expected error for traversal subdir")
	}
}

func TestMountVisibleTo(t *testing.T) {
	if !mountVisibleTo(config.ExternalMount{Name: "A"}, "anyone") {
		t.Error("no allowed users means visible to all")
	}
	if !mountVisibleTo(config.ExternalMount{Name: "A", AllowedUsers: []string{"alice"}}, "alice") {
		t.Error("alice should be visible")
	}
	if mountVisibleTo(config.ExternalMount{Name: "A", AllowedUsers: []string{"alice"}}, "bob") {
		t.Error("bob should not be visible")
	}
}

// The picker and the create routes ask the policy the worker's own question,
// so nothing is offered or queued that the worker would refuse later.
func TestDestinationsFollowThePolicy(t *testing.T) {
	ds := destinationServiceForTest()
	ds.DefaultDir = "/data/downloads"
	asked := map[string]bool{}
	ds.Allowed = func(userID int, base, subdir string) (bool, error) {
		asked[base+"|"+subdir] = true
		return userID == 1 && base == "/mnt/private/alice" && subdir != "refused", nil
	}
	got := ds.For(1)
	if len(got) != 1 || got[0].Path != "/mnt/private/alice" {
		t.Fatalf("offered %+v, want only the private root", got)
	}
	if base, sub, err := ds.Resolve(1, "/mnt/private/alice", "movies"); err != nil || base != "/mnt/private/alice" || sub != "movies" {
		t.Fatalf("allowed destination: %q %q %v", base, sub, err)
	}
	for name, try := range map[string][2]string{
		"offered to others, refused here": {"/mnt/library", ""},
		"refused subfolder":               {"/mnt/private/alice", "refused"},
		"default folder":                  {"", ""},
	} {
		if _, _, err := ds.Resolve(1, try[0], try[1]); !errors.Is(err, ErrDestinationRefused) {
			t.Errorf("%s: err = %v, want ErrDestinationRefused", name, err)
		}
	}
	if !asked["/data/downloads/alice|"] {
		t.Errorf("the default folder must be judged as the worker resolves it; asked %v", asked)
	}
	if _, _, err := ds.Resolve(1, "/etc", ""); err == nil || errors.Is(err, ErrDestinationRefused) {
		t.Errorf("a path that is no destination at all is invalid, not refused: %v", err)
	}
}

// Mounts are edited while the server runs: the list is read when it is asked.
func TestDestinationsReadMountsLive(t *testing.T) {
	ds := destinationServiceForTest()
	live := []config.ExternalMount{{Name: "New", Path: "/mnt/new"}}
	ds.LiveMounts = func() []config.ExternalMount { return live }
	if got := ds.For(1); len(got) != 3 || got[0].Path != "/mnt/new" {
		t.Fatalf("got %+v, want the live mount then the two promote destinations", got)
	}
	live = []config.ExternalMount{{Name: "Only", Path: "/mnt/only", AllowedUsers: []string{"bob"}}}
	if _, _, err := ds.Resolve(1, "/mnt/new", ""); err == nil {
		t.Fatal("a mount removed at runtime is still accepted")
	}
}

func TestDownloadsCreateAnswers403ForARefusedDestination(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ds := destinationServiceForTest()
	ds.Allowed = func(int, string, string) (bool, error) { return false, nil }
	r := gin.New()
	r.POST("/downloads", func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: 1, Role: auth.RoleUser}) }, DownloadsCreate(hgAStore(t), ds))
	body := `{"infoHash":"` + hgAValidHash + `","magnet":"` + MagnetPrefix + hgAValidHash + `","name":"x","fileIndex":0,"destBase":"/mnt/library"}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/downloads", strings.NewReader(body)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d (%s), want 403", w.Code, w.Body)
	}
}

// A policy that could not answer is not a refusal: nothing is offered, and a
// request is told to try again instead of being told "no".
func TestDestinationsTellUnknownFromRefused(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ds := destinationServiceForTest()
	ds.DefaultDir = "/data/downloads"
	ds.Allowed = func(int, string, string) (bool, error) { return false, errors.New("pq: connection refused") }
	if got := ds.For(1); len(got) != 0 {
		t.Fatalf("offered %+v while the policy could not be asked", got)
	}
	for name, base := range map[string]string{"a destination": "/mnt/library", "the default folder": ""} {
		_, _, err := ds.Resolve(1, base, "")
		if !errors.Is(err, ErrDestinationUnavailable) || errors.Is(err, ErrDestinationRefused) {
			t.Errorf("%s: err = %v, want ErrDestinationUnavailable", name, err)
		}
	}
	r := gin.New()
	r.POST("/downloads", func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: 1, Role: auth.RoleUser}) }, DownloadsCreate(hgAStore(t), ds))
	body := `{"infoHash":"` + hgAValidHash + `","magnet":"` + MagnetPrefix + hgAValidHash + `","name":"x","fileIndex":0,"destBase":"/mnt/library"}`
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/downloads", strings.NewReader(body)))
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "pq:") {
		t.Fatalf("status %d (%s), want 503 without the cause", w.Code, w.Body)
	}
}

// Browsing asks about the folder being listed, and a refusal reads as one.
func TestDestinationBrowseFollowsThePolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "open", "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "closed", "secret"), 0o755); err != nil {
		t.Fatal(err)
	}
	ds := &DestinationService{Mounts: []config.ExternalMount{{Name: "Root", Path: root}}}
	var unknown error
	ds.Allowed = func(_ int, _, subdir string) (bool, error) { return subdir != "closed", unknown }
	r := gin.New()
	r.GET("/browse", func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: 1, Role: auth.RoleUser}) }, DownloadsDestinationBrowse(ds))
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/browse?base="+root+"&path="+path, nil))
		return w
	}
	if w := get("open"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "inner") {
		t.Fatalf("allowed folder: %d (%s)", w.Code, w.Body)
	}
	if w := get("closed"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("refused folder: %d (%s), want 403 and no listing", w.Code, w.Body)
	}
	if w := get("../x"); w.Code != http.StatusBadRequest {
		t.Fatalf("traversal: %d, want 400", w.Code)
	}
	unknown = errors.New("database away")
	if w := get("open"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unanswered policy: %d (%s), want 503", w.Code, w.Body)
	}
}
