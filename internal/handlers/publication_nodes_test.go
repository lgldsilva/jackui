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

	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationnodes"
)

type fakeNodeList struct {
	list []publicationnodes.Node
	err  error
}

func (f fakeNodeList) List(context.Context) ([]publicationnodes.Node, error) { return f.list, f.err }

type grantsOf struct {
	list []publicationdrive.UserDestination
	err  error
}

func (g grantsOf) GrantedTo(context.Context, int64) ([]publicationdrive.UserDestination, error) {
	return g.list, g.err
}

func nodesRouter(nodes PublicationNodes, pub *fakePublisher) *gin.Engine {
	return nodesRouterFor(nodes, pub, fakeGranted{})
}

func nodesRouterFor(nodes PublicationNodes, pub *fakePublisher, grants interface {
	GrantedTo(context.Context, int64) ([]publicationdrive.UserDestination, error)
}) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{Publisher: pub, Intents: &fakeOwnerIntents{}, Destinations: grants,
		Nodes: nodes, NodeID: "homelab", UserOf: func(*gin.Context) (int64, bool) { return 5, true }})
	return r
}

func TestPublicationNodesRoute(t *testing.T) {
	seen := time.Unix(1_700_000_000, 0).UTC()
	r := nodesRouter(fakeNodeList{list: []publicationnodes.Node{
		{ID: "arm", Online: true, LastSeen: seen}, {ID: "homelab", Online: false, LastSeen: seen}}}, &fakePublisher{})
	code, body := call(t, r, http.MethodGet, "/api/publication/nodes", "")
	var got []publicationNodeView
	if err := json.Unmarshal([]byte(body), &got); code != http.StatusOK || err != nil {
		t.Fatalf("nodes: %d %s err=%v", code, body, err)
	}
	want := []publicationNodeView{{ID: "arm", Online: true, LastSeen: seen}, {ID: "homelab", LastSeen: seen, Self: true}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("nodes = %+v, want %+v", got, want)
	}
	if strings.Contains(body, "instance") || strings.Contains(body, "epoch") {
		t.Fatalf("the nodes route leaks lease internals: %s", body)
	}
	r = nodesRouter(fakeNodeList{err: errors.New("db down")}, &fakePublisher{})
	if code, _ := call(t, r, http.MethodGet, "/api/publication/nodes", ""); code != http.StatusInternalServerError {
		t.Fatalf("list failure: %d", code)
	}
}

// Only someone who can publish (a Drive grant) sees the nodes.
func TestPublicationNodesRouteNeedsADriveGrant(t *testing.T) {
	nodes := fakeNodeList{list: []publicationnodes.Node{{ID: "arm", Online: true}}}
	r := nodesRouterFor(nodes, &fakePublisher{}, grantsOf{})
	if code, body := call(t, r, http.MethodGet, "/api/publication/nodes", ""); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Fatalf("no grant: %d %s, want an empty list", code, body)
	}
	r = nodesRouterFor(nodes, &fakePublisher{}, grantsOf{err: errors.New("db down")})
	if code, _ := call(t, r, http.MethodGet, "/api/publication/nodes", ""); code != http.StatusInternalServerError {
		t.Fatalf("grant lookup failure: %d", code)
	}
}

func TestPublicationNodesRouteIsOffWithoutADirectory(t *testing.T) {
	r := nodesRouter(nil, &fakePublisher{})
	if code, _ := call(t, r, http.MethodGet, "/api/publication/nodes", ""); code != http.StatusNotFound {
		t.Fatalf("nodes without a directory: %d, want 404", code)
	}
}

// The picked node reaches the request service and comes back on the view,
// with the node running it.
func TestPublicationDirectRouteCarriesTheTargetNode(t *testing.T) {
	pub := &fakePublisher{}
	r := nodesRouter(fakeNodeList{}, pub)
	code, body := call(t, r, http.MethodPost, "/api/publication/direct",
		`{"infoHash":"abc","fileIndex":1,"accountId":"acct","logicalId":"library","targetNodeId":"arm"}`)
	if code != http.StatusCreated || pub.lastDirect.TargetNode != "arm" {
		t.Fatalf("direct: %d %s target=%q", code, body, pub.lastDirect.TargetNode)
	}
	var view map[string]any
	if err := json.Unmarshal([]byte(body), &view); err != nil || view["nodeId"] != "arm" || view["targetNodeId"] != "arm" {
		t.Fatalf("view=%v err=%v", view, err)
	}
	code, body = call(t, r, http.MethodPost, "/api/publication/direct", `{"infoHash":"abc","fileIndex":1,"accountId":"acct","logicalId":"library"}`)
	if code != http.StatusCreated || pub.lastDirect.TargetNode != "" || !strings.Contains(body, `"nodeId":"homelab"`) || strings.Contains(body, "targetNodeId") {
		t.Fatalf("automatic: %d %s target=%q", code, body, pub.lastDirect.TargetNode)
	}
}
