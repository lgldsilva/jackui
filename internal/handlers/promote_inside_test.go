package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// The promotion of a download by an ordinary user never writes outside the
// library, neither when asked nor when a restart resumes it. An entry of an older
// version, which did not record its library, is held to the configured ones.
func TestPromote_OrdinaryUserStaysInside(t *testing.T) {
	const none = ""
	for name, tc := range map[string]struct {
		subdir, base string
		link         bool
		status       int    // of the request; 0 = resumed by a restart
		recorded     bool   // the entry says its library
		dst          string // of the entry
		lands        string // below the test's root; none = stays at the source
	}{
		"allowed":                       {subdir: "new", status: 200, lands: "shared/new/movie.mkv"},
		"..":                            {subdir: "../outside", status: 400},
		"hidden ..":                     {subdir: "a/../../outside", status: 400},
		".*. is a name":                 {subdir: ".*./outside", status: 200, lands: "shared/.*./outside/movie.mkv"},
		"base of one's choice":          {base: "outside", status: 400},
		"link in the library":           {subdir: "l", link: true, status: 400},
		"new folder behind a link":      {subdir: "l/new", link: true, status: 400},
		"restart":                       {dst: "shared/new/movie.mkv", recorded: true, lands: "shared/new/movie.mkv"},
		"restart, link":                 {dst: "shared/l/movie.mkv", link: true, recorded: true},
		"restart, old entry":            {dst: "shared/new/movie.mkv", lands: "shared/new/movie.mkv"},
		"restart, old entry, link":      {dst: "shared/l/movie.mkv", link: true},
		"restart, old entry, elsewhere": {dst: "outside/movie.mkv"},
		"restart, old entry, similar":   {dst: "shared2/movie.mkv"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newPendingMove(t)
			ctx, root := t.Context(), t.TempDir()
			shared, outside := filepath.Join(root, "shared"), filepath.Join(root, "outside")
			if err := errors.Join(os.Mkdir(shared, 0o755), os.Mkdir(outside, 0o755), os.WriteFile(m.src, []byte("mine"), 0o644),
				m.store.SetFilePath(ctx, 0, 1, m.src), m.store.SetStatus(ctx, 0, 1, downloads.StatusCompleted)); err != nil {
				t.Fatal(err)
			}
			if tc.link {
				if err := os.Symlink(outside, filepath.Join(shared, "l")); err != nil {
					t.Skipf("no links here: %v", err)
				}
			}
			list, err := m.pending.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.pending.Remove(ctx, list[0].ID); err != nil {
				t.Fatal(err)
			}
			tr, waiting := hgADrainedTracker(t), 0
			if tc.status == 0 {
				entry, payload := list[0], promotePayload{DownloadID: 1, Queued: true}
				entry.Dst = filepath.Join(root, tc.dst)
				if tc.recorded {
					payload.Base = shared
				}
				raw, _ := json.Marshal(payload)
				entry.Payload = string(raw)
				if _, err := m.pending.Add(ctx, entry); err != nil {
					t.Fatal(err)
				}
				ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting(), Bases: BuildPromoteDests(shared, nil)})
				if tc.lands == none {
					waiting = 1 // refused, for somebody to look at
				}
			} else if got := askPromote(t, PromoteDeps{Store: m.store, Streamer: streamer.NewForTesting(), SharedDir: shared, Tracker: tr, Pending: m.pending}, tc.subdir, tc.base, root); got.Code != tc.status {
				t.Errorf("status = %d, want %d: %s", got.Code, tc.status, got.Body.String())
			}
			if !tr.WaitIdle(ctx) {
				t.Fatal("still running")
			}
			at := m.src
			if tc.lands != none {
				at = filepath.Join(root, tc.lands)
			}
			if got, err := os.ReadFile(at); err != nil || string(got) != "mine" {
				t.Errorf("%s = %q, %v", at, got, err)
			}
			if got := m.kept(t); got != waiting {
				t.Errorf("pending entries = %d, want %d", got, waiting)
			}
			for dir, want := range map[string]int{outside: 0, root: 2} {
				if got, err := os.ReadDir(dir); err != nil || len(got) != want {
					t.Errorf("%s holds %v, %v", dir, got, err)
				}
			}
		})
	}
}

func askPromote(t *testing.T, d PromoteDeps, subdir, base, root string) *httptest.ResponseRecorder {
	t.Helper()
	if base != "" {
		base = filepath.Join(root, base)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("auth.claims", &auth.Claims{UserID: 0, Username: "alice", Role: auth.RoleUser})
	})
	r.POST("/:id", DownloadsPromote(d))
	body, _ := json.Marshal(map[string]string{"targetSubdir": subdir, "targetBase": base})
	req := httptest.NewRequest("POST", "/1", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}
