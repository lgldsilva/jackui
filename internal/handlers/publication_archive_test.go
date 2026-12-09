package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type fakeArchive struct{ calls []string }

func (f *fakeArchive) intent(owner int64, id string, archived bool) (publicationintent.Intent, error) {
	switch id {
	case "pub-gone":
		return publicationintent.Intent{}, publicationintent.ErrNotFound
	case "pub-boom":
		return publicationintent.Intent{}, errors.New("db down")
	}
	dl := int64(9)
	in := publicationintent.Intent{ID: id, OwnerID: owner, State: publicationintent.RemoteVerified, SourcePath: "swarm/x/3",
		SeedRequested: true, SeedDownloadID: &dl}
	if archived {
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		in.ArchivedAt = &at
	}
	return in, nil
}

func (f *fakeArchive) Archive(_ context.Context, owner int64, id string) (publicationintent.Intent, error) {
	f.calls = append(f.calls, "archive "+id)
	return f.intent(owner, id, true)
}

func (f *fakeArchive) Unarchive(_ context.Context, owner int64, id string) (publicationintent.Intent, error) {
	f.calls = append(f.calls, "unarchive "+id)
	return f.intent(owner, id, false)
}

func archivePubRouter(arch PublicationArchive) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: &fakePublisher{}, Intents: &fakeOwnerIntents{},
		Destinations: fakeGranted{}, Archive: arch, UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	return r
}

// PUT archives (the view carries archivedAt and a parked seed reads as not
// seeding while still requested), DELETE unarchives; unknown is 404.
func TestPublicationArchiveRoutes(t *testing.T) {
	arch := &fakeArchive{}
	r := archivePubRouter(arch)
	code, body := call(t, r, http.MethodPut, "/api/publication/intents/pub-1/archive", "")
	var view map[string]any
	if err := json.Unmarshal([]byte(body), &view); err != nil || code != http.StatusOK ||
		view["archivedAt"] == nil || view["seeding"] != false || view["seedRequested"] != true {
		t.Fatalf("archive: %d %s", code, body)
	}
	code, body = call(t, r, http.MethodDelete, "/api/publication/intents/pub-1/archive", "")
	if err := json.Unmarshal([]byte(body), &view); err != nil || code != http.StatusOK ||
		view["archivedAt"] != nil || view["seeding"] != true {
		t.Fatalf("unarchive: %d %s", code, body)
	}
	if code, body := call(t, r, http.MethodPut, "/api/publication/intents/pub-gone/archive", ""); code != http.StatusNotFound ||
		!strings.Contains(body, `"code":"not_found"`) {
		t.Fatalf("unknown: %d %s", code, body)
	}
	if code, _ := call(t, r, http.MethodDelete, "/api/publication/intents/pub-boom/archive", ""); code != http.StatusInternalServerError {
		t.Fatalf("store error: %d", code)
	}
	if strings.Join(arch.calls, ",") != "archive pub-1,unarchive pub-1,archive pub-gone,unarchive pub-boom" {
		t.Fatalf("calls = %v", arch.calls)
	}
}

// Without an Archive dependency the routes are not mounted.
func TestPublicationArchiveRoutesOptional(t *testing.T) {
	r := archivePubRouter(nil)
	if code, _ := call(t, r, http.MethodPut, "/api/publication/intents/pub-1/archive", ""); code != http.StatusNotFound {
		t.Fatalf("unmounted: %d", code)
	}
}

// The list view always carries archivedAt (null when not archived).
func TestPublicationViewArchivedAt(t *testing.T) {
	b, _ := json.Marshal(viewOf(publicationintent.Intent{ID: "x", SourcePath: "swarm/x/1"}, nil))
	if !strings.Contains(string(b), `"archivedAt":null`) {
		t.Fatalf("view = %s", b)
	}
}
