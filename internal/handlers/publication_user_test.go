package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

type fakePublisher struct {
	err        error
	calls      []string
	lastDirect publicationrequest.DirectRequest
}

func (f *fakePublisher) PublishDownload(_ context.Context, user int64, id int, account, logical string) (publicationintent.Intent, error) {
	f.calls = append(f.calls, fmt.Sprintf("%d/%d/%s/%s", user, id, account, logical))
	if f.err != nil {
		return publicationintent.Intent{}, f.err
	}
	return publicationintent.Intent{ID: "pub-1", OwnerID: user, State: publicationintent.Staged, TargetAccountID: account, DestinationID: logical,
		AssetID: "torrent:x:1", ContentSize: 42, SourcePath: "torrent/x/1", CreatedAt: time.Unix(1, 0)}, nil
}

type fakeOwnerIntents struct {
	owners []int64
	limits []int
}

func (f *fakeOwnerIntents) ForOwner(_ context.Context, owner int64, limit int, _ ...string) ([]publicationintent.Intent, error) {
	f.owners = append(f.owners, owner)
	f.limits = append(f.limits, limit)
	return []publicationintent.Intent{{ID: "pub-9", OwnerID: owner, State: publicationintent.Failed, Failure: "source mismatch",
		TargetAccountID: "acct", DestinationID: "library", Remote: &publicationintent.RemoteObject{ObjectID: "drive-file-secret"}}}, nil
}

type fakeGranted struct{}

func (fakeGranted) GrantedTo(_ context.Context, user int64) ([]publicationdrive.UserDestination, error) {
	return []publicationdrive.UserDestination{{AccountID: "acct", LogicalID: fmt.Sprintf("lib-%d", user)}}, nil
}

func publicationUserRouter(user int64, authed bool, pub *fakePublisher, list *fakeOwnerIntents) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: pub, Intents: list, Destinations: fakeGranted{},
		UserOf: func(*gin.Context) (int64, bool) { return user, authed }})
	return r
}

func TestPublicationUserRoutesActForTheCallerOnly(t *testing.T) {
	pub, list := &fakePublisher{}, &fakeOwnerIntents{}
	r := publicationUserRouter(5, true, pub, list)

	if code, body := call(t, r, http.MethodGet, "/api/publication/destinations", ""); code != http.StatusOK || !strings.Contains(body, `"lib-5"`) {
		t.Fatalf("destinations: %d %s", code, body)
	}
	code, body := call(t, r, http.MethodPost, "/api/publication/intents", `{"downloadId":12,"accountId":"acct","logicalId":"library"}`)
	if code != http.StatusCreated || len(pub.calls) != 1 || pub.calls[0] != "5/12/acct/library" {
		t.Fatalf("create: %d %s calls=%v", code, body, pub.calls)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(body), &view); err != nil || view["id"] != "pub-1" || view["state"] != "staged" || view["logicalId"] != "library" {
		t.Fatalf("view=%v err=%v", view, err)
	}
	if _, leaked := view["sourcePath"]; leaked {
		t.Fatalf("the view exposes the source path: %v", view)
	}
	code, body = call(t, r, http.MethodGet, "/api/publication/intents", "")
	if code != http.StatusOK || len(list.owners) != 1 || list.owners[0] != 5 || !strings.Contains(body, `"source mismatch"`) {
		t.Fatalf("list: %d %s owners=%v", code, body, list.owners)
	}
	// The listing is bounded by MaxOwnerList (pack files are listed apart).
	if list.limits[0] != publicationintent.MaxOwnerList || publicationintent.MaxOwnerList < 500 {
		t.Fatalf("list limit = %d, want MaxOwnerList (%d) >= 500", list.limits[0], publicationintent.MaxOwnerList)
	}
	if strings.Contains(body, "drive-file-secret") {
		t.Fatalf("the list exposes the Drive file id: %s", body)
	}
}

func TestPublicationUserRoutesMapErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"invalid":     {publicationrequest.ErrInvalid, http.StatusBadRequest},
		"not found":   {publicationrequest.ErrNotFound, http.StatusNotFound},
		"not ready":   {publicationrequest.ErrNotReady, http.StatusConflict},
		"source":      {publicationrequest.ErrSource, http.StatusUnprocessableEntity},
		"duplicate":   {publicationrequest.ErrDuplicate, http.StatusConflict},
		"not allowed": {fmt.Errorf("%w: %w", publicationrequest.ErrNotAllowed, errors.New("db detail")), http.StatusForbidden},
		"internal":    {errors.New("pq: connection refused at 10.0.0.1"), http.StatusInternalServerError},
	} {
		r := publicationUserRouter(5, true, &fakePublisher{err: tc.err}, &fakeOwnerIntents{})
		code, body := call(t, r, http.MethodPost, "/api/publication/intents", `{"downloadId":1,"accountId":"a","logicalId":"l"}`)
		if code != tc.want {
			t.Fatalf("%s: %d %s, want %d", name, code, body, tc.want)
		}
		if strings.Contains(body, "10.0.0.1") || strings.Contains(body, "db detail") {
			t.Fatalf("%s: leaks internals: %s", name, body)
		}
	}
	r := publicationUserRouter(5, true, &fakePublisher{}, &fakeOwnerIntents{})
	if code, _ := call(t, r, http.MethodPost, "/api/publication/intents", `{"downloadId":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("bad body: %d", code)
	}
}

func TestPublicationUserRoutesRequireAnAuthenticatedUser(t *testing.T) {
	pub, list := &fakePublisher{}, &fakeOwnerIntents{}
	for _, tc := range []struct {
		user   int64
		authed bool
	}{{0, false}, {0, true}} {
		r := publicationUserRouter(tc.user, tc.authed, pub, list)
		for _, req := range [][2]string{{http.MethodGet, "/api/publication/destinations"}, {http.MethodGet, "/api/publication/intents"}, {http.MethodPost, "/api/publication/intents"}} {
			if code, _ := call(t, r, req[0], req[1], `{"downloadId":1,"accountId":"a","logicalId":"l"}`); code != http.StatusUnauthorized {
				t.Fatalf("user=%d authed=%t %s %s: %d, want 401", tc.user, tc.authed, req[0], req[1], code)
			}
		}
	}
	if len(pub.calls) != 0 || len(list.owners) != 0 {
		t.Fatalf("anonymous calls reached the service: %v %v", pub.calls, list.owners)
	}
}

func TestProtectedDownloadConflict(t *testing.T) {
	err := fmt.Errorf("%w: sensitive detail", publicationrequest.ErrProtected)
	r := publicationUserRouter(5, true, &fakePublisher{err: err}, &fakeOwnerIntents{})
	code, body := call(t, r, http.MethodPost, "/api/publication/intents", `{"downloadId":1,"accountId":"a","logicalId":"l"}`)
	var response struct{ Error string }
	if code != http.StatusConflict || json.Unmarshal([]byte(body), &response) != nil ||
		!strings.HasPrefix(response.Error, "private tracker:") || strings.Contains(body, "sensitive detail") {
		t.Fatalf("unexpected protected download response: %d %s", code, body)
	}
	if batchErrorText(t.Context(), err) != response.Error {
		t.Fatal("batch and single-file refusals must explain the same restriction")
	}
}
