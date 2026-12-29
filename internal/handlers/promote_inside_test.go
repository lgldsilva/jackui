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
// library, neither when asked nor when a restart resumes it.
func TestPromote_OrdinaryUserStaysInside(t *testing.T) {
	for name, tc := range map[string]struct {
		subdir, base string
		link, boot   bool
	}{
		"..":                           {subdir: "../outside"},
		"hidden ..":                    {subdir: "a/../../outside"},
		".*. is a name":                {subdir: ".*./outside"},
		"base of one's choice":         {base: "outside"},
		"link in the library":          {subdir: "l", link: true},
		"new folder behind a link":     {subdir: "l/new", link: true},
		"restart, link in the library": {link: true, boot: true},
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
			tr := hgADrainedTracker(t)
			if tc.boot {
				entry := list[0]
				entry.Dst = filepath.Join(shared, "l", "movie.mkv")
				payload, _ := json.Marshal(promotePayload{DownloadID: 1, Queued: true, Base: shared})
				entry.Payload = string(payload)
				if _, err := m.pending.Add(ctx, entry); err != nil {
					t.Fatal(err)
				}
				ReconcilePendingTransfers(TransferResume{Pending: m.pending, Tracker: tr, Downloads: m.store, Streamer: streamer.NewForTesting()})
			} else {
				if tc.base != "" {
					tc.base = filepath.Join(root, tc.base)
				}
				gin.SetMode(gin.TestMode)
				r := gin.New()
				r.Use(func(c *gin.Context) {
					c.Set("auth.claims", &auth.Claims{UserID: 0, Username: "alice", Role: auth.RoleUser})
				})
				r.POST("/:id", DownloadsPromote(PromoteDeps{Store: m.store, Streamer: streamer.NewForTesting(), SharedDir: shared, Tracker: tr, Pending: m.pending}))
				body, _ := json.Marshal(map[string]string{"targetSubdir": tc.subdir, "targetBase": tc.base})
				req := httptest.NewRequest("POST", "/1", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				t.Logf("%d %s", w.Code, w.Body.String())
			}
			if !tr.WaitIdle(ctx) {
				t.Fatal("still running")
			}
			if got, err := os.ReadDir(outside); err != nil || len(got) != 0 {
				t.Errorf("written outside: %v, %v", got, err)
			}
			if got, err := os.ReadDir(root); err != nil || len(got) != 2 {
				t.Errorf("root holds %v, %v", got, err)
			}
		})
	}
}
