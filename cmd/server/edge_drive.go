package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/edgelibrary"
	"github.com/lgldsilva/jackui/internal/edgeproxy"
	lh "github.com/lgldsilva/jackui/internal/handlers/local"
)

const (
	edgeAnswerKey      = "edge.localAnswer"
	errEdgeUnavailable = "drive unavailable on this server"
	// sourceMountParam names the mount a playback session will read. It is not
	// "mount": the access guard would judge the mount's root, which an account
	// with a single released subfolder may not open.
	sourceMountParam = "sourceMount"
	// mountStatTimeout bounds the primary's look at a mount that may be hung.
	mountStatTimeout = 5 * time.Second
	edgeMountsWait   = 4 * time.Second
)

// edgeLocalReads are the /api/local reads an edge answers for its own mounts.
// Everything else (mutations, whole-file cache, duplicate scan, the shared
// hidden list) is the primary's.
var edgeLocalReads = map[string]bool{
	"/list": true, "/walk": true, "/file": true, "/thumb": true, "/play": true, "/transcode": true,
	"/probe": true, "/transfer-status": true, "/audio/meta": true, "/audio/cover": true,
	"/sidecars": true, "/sidecar": true, "/subtrack": true, "/subtitles/auto": true,
	"/hls/index.m3u8": true, "/hls/seg": true,
}

// edgeDrive decides, once per request, whether this edge or the primary
// answers for a local mount. The router and the access guard share the answer.
type edgeDrive struct {
	node  *edgelibrary.Node
	relay gin.HandlerFunc
	own   gin.HandlerFunc // this node's local handlers (edgeLocalRouter)
	// mountsWait bounds the wait for the primary's mount list.
	mountsWait time.Duration
}

type outerContext struct{}

// edgeLocalRouter holds the primary's local routes for the requests this node
// answers. It is a second router because one route tree cannot have both them
// and the wildcard that keeps relaying everything else, future routes included.
// Authentication, limits and policy already ran: only their results cross over.
func edgeLocalRouter(deps *appDeps) gin.HandlerFunc {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		if outer, ok := c.Request.Context().Value(outerContext{}).(*gin.Context); ok {
			for k, v := range outer.Keys {
				c.Set(k, v)
			}
		}
	})
	api := r.Group("/api")
	registerLocalRoutes(api, deps)
	registerLocalHLSRoutes(api, deps)
	return func(c *gin.Context) {
		r.ServeHTTP(c.Writer, c.Request.WithContext(context.WithValue(c.Request.Context(), outerContext{}, c)))
	}
}

type edgeTarget struct {
	mount, path string
	// session: the request only names the mount its media will come from.
	session bool
}

// answer is Relayed, Unavailable or Ready for this request.
func (e *edgeDrive) answer(c *gin.Context) edgelibrary.State {
	if v, ok := c.Get(edgeAnswerKey); ok {
		return v.(edgelibrary.State)
	}
	s := e.judge(c)
	c.Set(edgeAnswerKey, s)
	return s
}

func (e *edgeDrive) judge(c *gin.Context) edgelibrary.State {
	t, ok := edgeTargetOf(c)
	if !ok {
		return edgelibrary.Relayed
	}
	s := e.node.State(t.mount)
	if s != edgelibrary.Ready || t.session {
		return s
	}
	username := ""
	if claims, ok := auth.ClaimsFromCtx(c); ok {
		username = claims.Username
	}
	if u := c.Query("user"); u != "" {
		username = u // only picks the folder to check; the handler authorizes it
	}
	if err := e.node.Check(t.mount, username, t.path); err != nil {
		log.Printf("Edge library %q: %v", t.mount, err)
		return edgelibrary.Unavailable
	}
	return edgelibrary.Ready
}

// edgeTargetOf names the mount of a request an edge may answer itself.
func edgeTargetOf(c *gin.Context) (edgeTarget, bool) {
	read := c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead
	query := edgeTarget{mount: c.Query("mount"), path: c.Query("path")}
	if strings.HasPrefix(c.Request.URL.Path, "/api/preview/") {
		return query, read && query.mount != ""
	}
	path, ok := strings.CutPrefix(c.Request.URL.Path, "/api/local")
	switch {
	case !ok:
		return edgeTarget{}, false
	case c.Request.Method == http.MethodPost && path == "/playback":
		t := edgeTarget{mount: c.Query(sourceMountParam), session: true}
		return t, t.mount != ""
	case c.Request.Method == http.MethodPost && path == "/play/batch":
		mount := peekMount(c)
		return edgeTarget{mount: mount}, mount != ""
	case !read:
		return edgeTarget{}, false
	case edgeLocalReads[path]:
		return query, query.mount != ""
	}
	if hash, found := strings.CutPrefix(path, "/subtitles/auto/"); found {
		hash, _, _ = strings.Cut(hash, "/")
		mount, rel, valid := lh.DecodeLocalPseudoHash(hash)
		return edgeTarget{mount: mount, path: rel}, valid
	}
	return edgeTarget{}, false
}

// peekMount reads "mount" from a JSON body and puts the body back. The group's
// body limit already applies.
func peekMount(c *gin.Context) string {
	if c.Request.Body == nil {
		return ""
	}
	raw, err := io.ReadAll(c.Request.Body)
	_ = c.Request.Body.Close()
	c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), errReader{err}))
	var body struct {
		Mount string `json:"mount"`
	}
	if err != nil || json.Unmarshal(raw, &body) != nil {
		return ""
	}
	return body.Mount
}

// errReader ends a restored body the way the original one ended.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	return 0, io.EOF
}

// route answers /api/local. An unavailable library is a 503, never a silent
// relay. The mount list is the primary's (it includes this node's mounts under
// the same names) unless the primary is unreachable: then it is this node's.
func (e *edgeDrive) route(c *gin.Context) {
	switch e.answer(c) {
	case edgelibrary.Ready:
		e.own(c)
	case edgelibrary.Unavailable:
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": errEdgeUnavailable})
	default:
		if c.Request.URL.Path == "/api/local/hls/seg" && c.Query("mount") == "" {
			// Every playlist writes the mount on its segments; without it nobody
			// can tell which node holds the session.
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "edge playback segment source context unavailable"})
			return
		}
		if c.Request.Method == http.MethodGet && c.Request.URL.Path == "/api/local/mounts" {
			e.relayMounts(c)
			return
		}
		e.relay(c)
		c.Abort()
	}
}

// relayMounts asks the primary for the mount list and answers with this node's
// own when it does not come in time: a primary that lost power leaves
// connections that look alive for minutes.
func (e *edgeDrive) relayMounts(c *gin.Context) {
	original := c.Request
	ctx, cancel := context.WithTimeout(original.Context(), e.mountsWait)
	defer cancel()
	c.Request = original.WithContext(edgeproxy.WithFallback(ctx, func() {
		c.Request = original
		e.own(c)
	}))
	e.relay(c)
	c.Abort()
}

// preview is route for /api/preview: only a ?mount= source concerns it, and a
// mount served here goes through the hidden-folder curtain the relay skips.
func (e *edgeDrive) preview(curtain gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Query("mount") == "" {
			c.Next()
			return
		}
		if e.answer(c) == edgelibrary.Ready {
			curtain(c)
			return
		}
		e.route(c)
	}
}

// relayed is the access guard's question: does the primary apply the policy?
// A refused request (Unavailable) reaches no handler either.
func (e *edgeDrive) relayed(c *gin.Context) bool { return e.answer(c) != edgelibrary.Ready }

// initEdgeLibraries starts the primary's publisher or the edge's node.
func initEdgeLibraries(deps *appDeps) {
	if deps.db == nil || deps.localBrowser == nil {
		return
	}
	store, err := edgelibrary.NewStore(deps.db)
	if err != nil {
		log.Printf("Warning: edge libraries disabled: %v", err)
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	deps.addCleanup(stop)
	if !deps.cfg.IsEdge() {
		deps.edgePublisher = edgelibrary.NewPublisher(store, deps.localBrowser.Effective, mountKeyOf(deps))
		go deps.edgePublisher.Run(ctx)
		return
	}
	if !deps.cfg.Node.EdgeLocalPlayback {
		return
	}
	if !deps.cfg.External.DisableLocalCache {
		log.Printf("WARNING: this edge serves its own mounts with the whole-file cache on (50 GB by default); rclone already caches: set JACKUI_DISABLE_LOCAL_CACHE=true")
	}
	node := edgelibrary.NewNode(edgelibrary.NodeConfig{Published: store, Mounts: deps.cfg.MountsSnapshot(), Browser: deps.localBrowser})
	deps.useEdgeNode(node)
	go node.Run(ctx)
}

// useEdgeNode makes node the judge of local requests and of their rules.
func (d *appDeps) useEdgeNode(node *edgelibrary.Node) {
	d.edgeDrive = &edgeDrive{node: node, mountsWait: edgeMountsWait}
	if d.access != nil {
		d.access.RelayLocal = d.edgeDrive.relayed
		d.access.MountKey = node.MountKey
	}
}

// mountKeyOf reads a mount's rule key without hanging on a dead mount.
func mountKeyOf(deps *appDeps) func(string) (string, error) {
	fs := boundedfs.New(mountStatTimeout)
	return func(mount string) (string, error) {
		root, err := deps.localBrowser.JoinPathFor(mount, "", "")
		if err != nil {
			return "", err
		}
		info, err := fs.Stat(root)
		if err != nil || !info.IsDir() {
			return "", errors.Join(access.ErrUnavailable, err)
		}
		return access.MountFingerprintOf(root, deps.localBrowser.IsUserSubpath(mount), info)
	}
}
