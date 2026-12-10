package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

func (f *fakePublisher) PublishDirect(_ context.Context, user int64, r publicationrequest.DirectRequest) (publicationintent.Intent, error) {
	f.calls = append(f.calls, fmt.Sprintf("direct %d/%s/%s/%d/%s/%s", user, r.InfoHash, r.Magnet, r.FileIndex, r.Account, r.Logical))
	f.lastDirect = r
	if f.err != nil {
		return publicationintent.Intent{}, f.err
	}
	node := r.TargetNode
	if node == "" {
		node = "homelab"
	}
	return publicationintent.Intent{ID: "pub-d", OwnerID: user, State: publicationintent.Staged, TargetAccountID: r.Account, DestinationID: r.Logical,
		AssetID: "torrent:x:3", ContentSize: 100, SourcePath: "swarm/x/3", DisplayName: "movie.mkv", CreatedAt: time.Unix(1, 0),
		SourceNodeID: node, TargetNodeID: r.TargetNode}, nil
}

func (f *fakeOwnerIntents) Cancel(_ context.Context, owner int64, id string) (publicationintent.Intent, error) {
	f.owners = append(f.owners, owner)
	switch id {
	case "pub-gone":
		return publicationintent.Intent{}, publicationintent.ErrNotFound
	case "pub-done":
		return publicationintent.Intent{}, publicationintent.ErrConflict
	}
	return publicationintent.Intent{ID: id, OwnerID: owner, State: publicationintent.Failed, Failure: publicationintent.CancelledFailure, SourcePath: "swarm/x/3"}, nil
}

type fakeProgress map[string]int64

func (f fakeProgress) BytesRead(sourcePath string) (int64, bool) {
	n, ok := f[sourcePath]
	return n, ok
}

func directRouter(pub *fakePublisher, list *fakeOwnerIntents, progress PublicationProgress) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: pub, Intents: list, Destinations: fakeGranted{},
		Progress: progress, UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	return r
}

func TestPublicationDirectRoute(t *testing.T) {
	pub, list := &fakePublisher{}, &fakeOwnerIntents{}
	r := directRouter(pub, list, fakeProgress{"pub-d": 40})
	code, body := call(t, r, http.MethodPost, "/api/publication/direct",
		`{"magnet":"magnet:?xt=urn:btih:abc","infoHash":"abc","fileIndex":3,"accountId":"acct","logicalId":"library"}`)
	if code != http.StatusCreated || len(pub.calls) != 1 || pub.calls[0] != "direct 5/abc/magnet:?xt=urn:btih:abc/3/acct/library" {
		t.Fatalf("direct: %d %s calls=%v", code, body, pub.calls)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(body), &view); err != nil || view["name"] != "movie.mkv" || view["sourceMode"] != "swarm" || view["progressBytes"] != float64(40) {
		t.Fatalf("view=%v err=%v", view, err)
	}
	if code, _ := call(t, r, http.MethodPost, "/api/publication/direct", `{"fileIndex":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("malformed body: %d", code)
	}
}

func TestPublicationDirectErrors(t *testing.T) {
	for err, want := range map[error]int{
		publicationrequest.ErrUnsupported: http.StatusNotImplemented,
		publicationrequest.ErrUnavailable: http.StatusBadGateway,
		publicationrequest.ErrPrivate:     http.StatusConflict,
		publicationrequest.ErrNotReady:    http.StatusConflict,
		publicationrequest.ErrNotAllowed:  http.StatusForbidden,
		publicationrequest.ErrUnknownNode: http.StatusConflict,
		publicationrequest.ErrOtherNode:   http.StatusConflict,
	} {
		r := directRouter(&fakePublisher{err: err}, &fakeOwnerIntents{}, nil)
		code, body := call(t, r, http.MethodPost, "/api/publication/direct", `{"infoHash":"abc","fileIndex":0,"accountId":"a","logicalId":"l"}`)
		if code != want || !strings.Contains(body, `"error"`) {
			t.Errorf("%v: %d %s, want %d", err, code, body, want)
		}
	}
}

func TestPublicationCancelRoute(t *testing.T) {
	list := &fakeOwnerIntents{}
	r := directRouter(&fakePublisher{}, list, nil)
	code, body := call(t, r, http.MethodDelete, "/api/publication/intents/pub-7", "")
	if code != http.StatusOK || !strings.Contains(body, `"failure":"cancelled"`) || list.owners[0] != 5 {
		t.Fatalf("cancel: %d %s owners=%v", code, body, list.owners)
	}
	if code, _ := call(t, r, http.MethodDelete, "/api/publication/intents/pub-gone", ""); code != http.StatusNotFound {
		t.Fatalf("unknown: %d", code)
	}
	if code, _ := call(t, r, http.MethodDelete, "/api/publication/intents/pub-done", ""); code != http.StatusConflict {
		t.Fatalf("past cancellation: %d", code)
	}
}
