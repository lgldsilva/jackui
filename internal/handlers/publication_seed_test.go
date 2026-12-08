package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

type fakeSeeds struct{ calls []string }

func (f *fakeSeeds) seedIntent(owner int64, id string, requested bool) (publicationintent.Intent, error) {
	switch id {
	case "pub-gone":
		return publicationintent.Intent{}, publicationintent.ErrNotFound
	case "pub-local":
		return publicationintent.Intent{}, publicationintent.ErrNotSwarmSource
	case "pub-plain", "pub-d-plain":
		return publicationintent.Intent{}, publicationintent.ErrNotSeedable
	case "pub-failed":
		return publicationintent.Intent{}, publicationintent.ErrConflict
	case "pub-revoked":
		return publicationintent.Intent{}, publicationintent.ErrSeedNotGranted
	case "pub-busy":
		return publicationintent.Intent{}, publicationintent.ErrNodeLeaseLost
	}
	dl := int64(9)
	return publicationintent.Intent{ID: id, OwnerID: owner, State: publicationintent.RemoteVerified, SourcePath: "swarm/x/3",
		SeedRequested: requested, SeedDownloadID: &dl, SeedError: "file not found on the Drive mount"}, nil
}

func (f *fakeSeeds) RequestSeed(_ context.Context, owner int64, id string) (publicationintent.Intent, error) {
	f.calls = append(f.calls, "request "+id)
	return f.seedIntent(owner, id, true)
}

func (f *fakeSeeds) StopSeed(_ context.Context, owner int64, id string) (publicationintent.Intent, error) {
	f.calls = append(f.calls, "stop "+id)
	return f.seedIntent(owner, id, false)
}

func seedRouter(seeds *fakeSeeds, pub *fakePublisher) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: pub, Intents: &fakeOwnerIntents{}, Destinations: fakeGranted{},
		Seeds: seeds, UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	return r
}

func TestPublicationSeedRoutes(t *testing.T) {
	seeds := &fakeSeeds{}
	r := seedRouter(seeds, &fakePublisher{})
	code, body := call(t, r, http.MethodPost, "/api/publication/intents/pub-1/seed", "")
	var view map[string]any
	if err := json.Unmarshal([]byte(body), &view); err != nil || code != http.StatusOK ||
		view["seedRequested"] != true || view["seeding"] != true || view["seedError"] != "file not found on the Drive mount" {
		t.Fatalf("request: %d %s", code, body)
	}
	code, body = call(t, r, http.MethodDelete, "/api/publication/intents/pub-1/seed", "")
	if err := json.Unmarshal([]byte(body), &view); err != nil || code != http.StatusOK || view["seedRequested"] != false {
		t.Fatalf("stop: %d %s", code, body)
	}
	for id, want := range map[string]struct {
		status int
		code   string
	}{
		"pub-gone":    {404, "not_found"},
		"pub-local":   {409, "not_direct_publication"},
		"pub-plain":   {422, "destination_not_seedable"},
		"pub-failed":  {409, "publication_failed"},
		"pub-revoked": {403, "not_granted"},
		"pub-busy":    {409, "publication_busy"},
	} {
		code, body := call(t, r, http.MethodPost, "/api/publication/intents/"+id+"/seed", "")
		if code != want.status || !strings.Contains(body, `"error"`) || !strings.Contains(body, `"code":"`+want.code+`"`) {
			t.Fatalf("%s: %d %s, want %d/%s", id, code, body, want.status, want.code)
		}
	}
	if code, _ := call(t, r, http.MethodDelete, "/api/publication/intents/pub-gone/seed", ""); code != http.StatusNotFound {
		t.Fatalf("stop unknown: %d, want 404", code)
	}
	if code, body := call(t, r, http.MethodPost, "/api/publication/intents/pub-local/seed", ""); !strings.Contains(body, "only available for direct publications") {
		t.Fatalf("not swarm message: %d %s", code, body)
	}
}

// A seed-less view reports seeding=false and omits seedError.
func TestPublicationViewSeedFields(t *testing.T) {
	v := viewOf(publicationintent.Intent{ID: "x", SourcePath: "swarm/x/1"}, nil)
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"seedRequested":false`) || !strings.Contains(string(b), `"seeding":false`) || strings.Contains(string(b), "seedError") {
		t.Fatalf("view = %s", b)
	}
}

func TestPublicationDirectWithSeed(t *testing.T) {
	seeds := &fakeSeeds{}
	r := seedRouter(seeds, &fakePublisher{})
	code, body := call(t, r, http.MethodPost, "/api/publication/direct", `{"infoHash":"abc","fileIndex":3,"accountId":"acct","logicalId":"library","seed":true}`)
	if code != http.StatusCreated || len(seeds.calls) != 1 || seeds.calls[0] != "request pub-d" || !strings.Contains(body, `"seedRequested":true`) {
		t.Fatalf("direct+seed: %d %s calls=%v", code, body, seeds.calls)
	}
	seeds.calls = nil
	if code, _ := call(t, r, http.MethodPost, "/api/publication/direct", `{"infoHash":"abc","fileIndex":3,"accountId":"acct","logicalId":"library"}`); code != http.StatusCreated || len(seeds.calls) != 0 {
		t.Fatalf("direct without seed: %d calls=%v", code, seeds.calls)
	}
}

// Asking to seed to a destination that cannot be seeded from still creates
// the publication: the view just reports no seed request.
func TestPublicationDirectWithSeedOnAPlainDestination(t *testing.T) {
	seeds := &fakeSeeds{}
	pub := &fakePublisher{}
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: plainDirect{pub}, Intents: &fakeOwnerIntents{}, Destinations: fakeGranted{},
		Seeds: seeds, UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	code, body := call(t, r, http.MethodPost, "/api/publication/direct", `{"infoHash":"abc","fileIndex":3,"accountId":"acct","logicalId":"plain","seed":true}`)
	if code != http.StatusCreated || !strings.Contains(body, `"seedRequested":false`) {
		t.Fatalf("plain destination: %d %s", code, body)
	}
}

// plainDirect returns its publications under the id the fake seeds refuse.
type plainDirect struct{ *fakePublisher }

func (p plainDirect) PublishDirect(ctx context.Context, user int64, r publicationrequest.DirectRequest) (publicationintent.Intent, error) {
	in, err := p.fakePublisher.PublishDirect(ctx, user, r)
	in.ID = "pub-d-plain"
	return in, err
}
