package transmissionrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

const errListDownloads = "failed to list downloads: %v"

// Anti-DoS bound on the RPC body. torrent-add may carry the .torrent as
// base64 ("metainfo"), so the body must fit the shared .torrent cap
// (torrentcap.MaxBytes) once encoded, plus the JSON envelope. A body that size
// is held raw, unmarshalled and base64-decoded (~250 MB peak); the route is
// authenticated (*arr clients), unlike the guest-reachable add-file.
var maxRPCBodyBytes = torrentcap.MaxBase64Bytes + torrentcap.MultipartSlack

// Constantes para literais duplicados (evita S1192 no Sonar e erros de digitação).
const (
	keyAltSpeedDown = "alt-speed-down"
	keyAltSpeedUp   = "alt-speed-up"
	keyAltSpeedEn   = "alt-speed-enabled"

	keySpeedLimitDown   = "speed-limit-down"
	keySpeedLimitUp     = "speed-limit-up"
	keySpeedLimitDownEn = "speed-limit-down-enabled"
	keySpeedLimitUpEn   = "speed-limit-up-enabled"

	keyStartAdded    = "start-added-torrents"
	keyDLQueueEn     = "download-queue-enabled"
	keyDLQueueSize   = "download-queue-size"
	keySeedQueueEn   = "seed-queue-enabled"
	keySeedQueueSize = "seed-queue-size"

	magnetPrefix = "magnet:?xt=urn:btih:"

	valUnsupportedFilename = "unsupported filename — provide a magnet URI, infoHash, or torrent URL"

	// headerTransmissionSessionID is the CSRF session-id header of the Transmission
	// RPC handshake (used on the 409 emit + the GET/POST session lookups).
	headerTransmissionSessionID = "X-Transmission-Session-Id"
)

type rpcRequest struct {
	Method    string                 `json:"method"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
	Tag       int                    `json:"tag,omitempty"`
}

// rpcIdentity is the authenticated RPC caller: which user's download rows it
// may act on, and whether it gets admin (cross-user) visibility. Guest users
// never get past resolveSessionUser, so every identity that reaches dispatch
// is a user or an admin.
type rpcIdentity struct {
	userID int
	admin  bool
	// sessionID is the session this request authenticated with ("" when auth
	// is disabled). session-get echoes it back to its owner only.
	sessionID string
}

// owns reports whether ident may see/act on a download row. Admins keep full
// visibility across users; everyone else is confined to their own rows.
func (ident rpcIdentity) owns(d downloads.Download) bool {
	return ident.admin || d.UserID == ident.userID
}

type rpcResponse struct {
	Result    string                 `json:"result"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
	Tag       int                    `json:"tag,omitempty"`
}

// JSON-RPC 2.0 request (Transmission 4.1.0+)
type jsonRPCReq struct {
	JSONRPC string                 `json:"jsonrpc"`
	Method  string                 `json:"method"`
	Params  map[string]interface{} `json:"params,omitempty"`
	ID      interface{}            `json:"id"`
}

// JSON-RPC 2.0 response
type jsonRPCResp struct {
	JSONRPC string      `json:"jsonrpc"`
	Result  interface{} `json:"result,omitempty"`
	Error   *jsonRPCErr `json:"error,omitempty"`
	ID      interface{} `json:"id"`
}

type jsonRPCErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Handler struct {
	store       *downloads.Store
	streamer    *streamer.Streamer
	authStore   *auth.Store
	accessCheck func(context.Context, int, bool) (bool, bool)
	dataDir     string
	downloadDir string
	// sharedDir + autoPromote drive the *arr auto-promote: when autoPromote() is
	// on, an *arr download's reported download-dir is sharedDir/<category> — the
	// Transmission-style completed-downloads tree where the worker actually places
	// the finished files (downloads.PromoteDir), so the *arr import from the right
	// path. nil autoPromote ⇒ feature off (reports the plain downloadDir).
	sharedDir   string
	autoPromote func() bool

	// lockout guards the Basic-Auth password-verify path against brute force.
	// Optional (nil = disabled) so tests and existing callers don't have to
	// wire it; production calls SetLockout right after NewHandler.
	lockout *auth.Lockout

	// saveRateLimits persists the global caps (SetRateLimitSaver).
	saveRateLimits func(down, up *int64) error

	// torrent-remove (remove.go, purge.go). now is a seam for tests.
	remover DownloadRemover
	moves   MoveLister
	now     func() time.Time

	mu sync.RWMutex
	// sessionID → authenticated client (see rpc_sessions.go). Empty when auth
	// is disabled: every request is then the system identity.
	sessions map[string]rpcSession

	// Mutable session state (set via session-set)
	altSpeedEnabled      bool
	altSpeedDown         int
	altSpeedUp           int
	startAddedTorrents   bool
	downloadQueueEnabled bool
	downloadQueueSize    int
	seedQueueEnabled     bool
	seedQueueSize        int

	// Port test caching (port-test RPC)
	portTestResult     bool
	portTestCheckedAt  time.Time
	portTestInProgress bool
}

func NewHandler(store *downloads.Store, s *streamer.Streamer, authStore *auth.Store, dataDir, downloadDir, sharedDir string, autoPromote func() bool) *Handler {
	return &Handler{
		store:                store,
		streamer:             s,
		authStore:            authStore,
		dataDir:              dataDir,
		downloadDir:          downloadDir,
		sharedDir:            sharedDir,
		autoPromote:          autoPromote,
		sessions:             make(map[string]rpcSession),
		startAddedTorrents:   true,
		downloadQueueEnabled: true,
		downloadQueueSize:    5,
		seedQueueEnabled:     false,
		seedQueueSize:        10,
		altSpeedDown:         50,
		altSpeedUp:           50,
		now:                  time.Now,
	}
}

// SetLockout wires the brute-force guard for the Basic-Auth password-verify
// path. Call right after NewHandler in production wiring; leaving it unset
// (nil) disables lockout (tests).
func (h *Handler) SetLockout(l *auth.Lockout) {
	h.lockout = l
}

// SetAccessCheck installs the server policy before the router is published.
// It is evaluated again for every RPC, including pre-existing sessions.
func (h *Handler) SetAccessCheck(check func(context.Context, int, bool) (bool, bool)) {
	h.accessCheck = check
}

func (h *Handler) RegisterRoutes(router *gin.Engine) {
	router.POST("/transmission/rpc", h.rpcHandler)
	// *arr clients (Sonarr/Radarr/Prowlarr) fetch the CSRF session-id with a GET
	// to /transmission/rpc BEFORE POSTing — the real Transmission daemon answers
	// any session-less request with 409 + X-Transmission-Session-Id. Without this
	// the GET fell through to the SPA (200 HTML, no session header) and the client
	// reported "Authentication failure". Mirror Transmission's handshake on GET.
	router.GET("/transmission/rpc", h.rpcSessionProbe)
}

// confinePath limpa um caminho vindo do cliente RPC e exige que ele esteja
// dentro de um dos diretórios permitidos (downloadDir/dataDir). Sem isso, um
// cliente poderia apontar set-location/free-space pra fora da árvore de download
// (path traversal) e influenciar quais arquivos o streamer abre depois.
func (h *Handler) confinePath(p string) (string, bool) {
	if p == "" {
		return "", false
	}
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", false
	}
	for _, root := range []string{h.downloadDir, h.dataDir} {
		if root == "" {
			continue
		}
		rabs, rerr := filepath.Abs(root)
		if rerr != nil {
			continue
		}
		if abs == rabs || strings.HasPrefix(abs, rabs+string(os.PathSeparator)) {
			return abs, true
		}
	}
	return "", false
}

func (h *Handler) rpcHandler(c *gin.Context) {
	sessionID := c.GetHeader(headerTransmissionSessionID)

	ident, ok := h.resolveSessionUser(c, sessionID)
	if !ok {
		return
	}

	if h.accessCheck != nil {
		ok, ident.admin = h.accessCheck(c.Request.Context(), ident.userID, ident.admin)
		if !ok {
			c.JSON(http.StatusForbidden, rpcResponse{Result: "permission denied"})
			return
		}
	}

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxRPCBodyBytes)
	body, err := c.GetRawData()
	if err != nil {
		c.JSON(http.StatusBadRequest, rpcResponse{Result: "invalid request"})
		return
	}

	var probe struct {
		JSONRPC string `json:"jsonrpc"`
	}
	if json.Unmarshal(body, &probe) == nil && probe.JSONRPC == "2.0" {
		h.handleJSONRPC(c, body, ident)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, rpcResponse{Result: "invalid request"})
		return
	}

	resp := h.dispatch(req, ident)
	if req.Tag > 0 {
		resp.Tag = req.Tag
	}
	c.JSON(http.StatusOK, resp)
}

// rejectUnauthorized answers 401-style: the credentials verified but identify
// a user that may not use the RPC (role guest). The WWW-Authenticate challenge
// is what Basic clients expect on a definitive credential rejection.
func rejectUnauthorized(c *gin.Context) {
	c.Header("WWW-Authenticate", `Basic realm="transmission"`)
	c.JSON(http.StatusUnauthorized, rpcResponse{Result: "unauthorized"})
}

// rejectIfLocked mirrors handlers.Login's respondIfLocked: refuse with
// 429 + Retry-After while the username is locked out by consecutive password
// failures. Returns true when the request was answered (caller must stop).
func (h *Handler) rejectIfLocked(c *gin.Context, username string) bool {
	if h.lockout == nil {
		return false
	}
	locked, rem := h.lockout.Locked(username)
	if !locked {
		return false
	}
	c.Header("Retry-After", strconv.Itoa(int(rem.Seconds())+1))
	c.JSON(http.StatusTooManyRequests, rpcResponse{Result: "too many failed login attempts — try again later"})
	return true
}

// handleJSONRPC processes a JSON-RPC 2.0 request (Transmission 4.1.0+).
func (h *Handler) handleJSONRPC(c *gin.Context, body []byte, ident rpcIdentity) {
	var req jsonRPCReq
	if err := json.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, jsonRPCResp{
			JSONRPC: "2.0",
			Error:   &jsonRPCErr{Code: -32700, Message: "Parse error"},
		})
		return
	}

	// Convert method name: session_get → session-get
	method := strings.ReplaceAll(req.Method, "_", "-")

	// Convert params keys: download_dir → download-dir (internal format).
	// JSON-RPC 2.0 calls may legitimately omit "params" (e.g. session-get,
	// session-stats, port-test) — treat a nil params as an empty arg map so
	// those dispatch normally instead of failing with -32602.
	params := req.Params
	if params == nil {
		params = map[string]interface{}{}
	}
	converted := convertMapKeys(params, snakeToKebab)
	paramsMap, ok := converted.(map[string]interface{})
	if !ok {
		log.Printf("transmissionrpc: convertMapKeys did not return map[string]interface{} (got %T)", converted)
		c.JSON(http.StatusBadRequest, jsonRPCResp{
			JSONRPC: "2.0",
			Error: &jsonRPCErr{
				Code:    -32602, // Invalid params
				Message: "invalid parameters format",
			},
			ID: req.ID,
		})
		return
	}
	params = paramsMap

	internalReq := rpcRequest{
		Method:    method,
		Arguments: params,
	}
	resp := h.dispatch(internalReq, ident)

	// Build JSON-RPC 2.0 response
	jsonResp := jsonRPCResp{
		JSONRPC: "2.0",
		ID:      req.ID,
	}

	if resp.Result == "success" {
		if resp.Arguments != nil {
			jsonResp.Result = convertMapKeys(resp.Arguments, toSnakeCase)
		} else {
			jsonResp.Result = map[string]interface{}{}
		}
	} else {
		jsonResp.Error = &jsonRPCErr{
			Code:    1,
			Message: resp.Result,
		}
	}

	// Notifications (no id) → HTTP 204 No Content
	if req.ID == nil {
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(http.StatusOK, jsonResp)
}

// ─── Protocol conversion helpers ───────────────────────────────────────────

// convertMapKeys recursively transforms all map keys using fn.
func convertMapKeys(v interface{}, fn func(string) string) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(val))
		for k, vv := range val {
			out[fn(k)] = convertMapKeys(vv, fn)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(val))
		for i, item := range val {
			out[i] = convertMapKeys(item, fn)
		}
		return out
	default:
		return v
	}
}

// snakeToKebab converts download_dir → download-dir.
func snakeToKebab(s string) string {
	return strings.ReplaceAll(s, "_", "-")
}

// toSnakeCase converts any case to snake_case:
//
//	download-dir → download_dir      (kebab)
//	seedRatioLimit → seed_ratio_limit (camel)
//	rpc_version → rpc_version         (already snake)
func toSnakeCase(s string) string {
	s = strings.ReplaceAll(s, "-", "_")
	var result strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				result.WriteRune('_')
			}
			result.WriteRune(unicode.ToLower(r))
		} else {
			result.WriteRune(r)
		}
	}
	if result.Len() == 0 {
		return s
	}
	return result.String()
}

func (h *Handler) dispatch(req rpcRequest, ident rpcIdentity) rpcResponse {
	args := req.Arguments
	if args == nil {
		args = make(map[string]interface{})
	}

	if adminOnlyMethods[req.Method] && !ident.admin {
		return failResp("forbidden: admin only")
	}

	switch req.Method {
	case "session-get":
		return h.methodSessionGet(ident.sessionID)
	case "session-set":
		return h.methodSessionSet(args)
	case "session-stats":
		return h.methodSessionStats()
	case "session-close":
		return h.methodSessionClose()
	case "torrent-add":
		return h.methodTorrentAdd(args, ident.userID)
	case "torrent-get":
		return h.methodTorrentGet(args, ident)
	case "torrent-set":
		return h.methodTorrentSet(args, ident)
	case "torrent-start":
		return h.methodTorrentStart(args, ident)
	case "torrent-stop":
		return h.methodTorrentStop(args, ident)
	case "torrent-start-now":
		return h.methodTorrentStartNow(args, ident)
	case "torrent-verify":
		return h.methodTorrentVerify(args, ident)
	case "torrent-reannounce":
		return h.methodTorrentReannounce(args, ident)
	case "torrent-remove":
		return h.methodTorrentRemove(args, ident)
	case "torrent-set-location":
		return h.methodTorrentSetLocation(args, ident)
	case "torrent-rename-path":
		return successResp(nil)
	case "port-test":
		return h.methodPortTest()
	case "blocklist-update":
		return successResp(map[string]interface{}{"blocklist-size": 0})
	case "free-space":
		return h.methodFreeSpace(args)
	case "group-get":
		return h.methodGroupGet(args)
	case "group-set":
		return h.methodGroupSet(args)
	case "queue-move-top":
		return h.methodQueueMove(args, "top")
	case "queue-move-up":
		return h.methodQueueMove(args, "up")
	case "queue-move-down":
		return h.methodQueueMove(args, "down")
	case "queue-move-bottom":
		return h.methodQueueMove(args, "bottom")
	default:
		log.Printf("transmission-rpc: unhandled method %q", req.Method)
		return rpcResponse{Result: "no such method"}
	}
}

func successResp(args map[string]interface{}) rpcResponse {
	return rpcResponse{Result: "success", Arguments: args}
}

func failResp(msg string) rpcResponse {
	return rpcResponse{Result: msg}
}

// rpcCtx is the ctx for the RPC handler's store calls. The Transmission API is
// driven by automation (*arr) and its methods list rows and then mutate them
// (pause + persist, remove + delete): a client that hangs up mid-request must
// not leave that sequence half applied, so these calls deliberately do not take
// the request ctx. Every call is a single short statement.
func rpcCtx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), rpcCallTimeout)
	_ = cancel // released by the timeout; there is no request to hand it back to
	return ctx
}

// rpcCallTimeout bounds one RPC store call (they are single short statements).
const rpcCallTimeout = 30 * time.Second

// forEachDownload applies fn to every download matching ids within the
// caller's scope (non-admins only ever see their own rows). When ids is nil
// (omitted), applies to ALL downloads in scope. Returns success when no
// downloads match.
func (h *Handler) forEachDownload(ids map[int]bool, ident rpcIdentity, fn func(d downloads.Download) error) rpcResponse {
	if h.store == nil {
		return successResp(nil)
	}
	all, err := h.store.ListAll(rpcCtx())
	if err != nil {
		return failResp(fmt.Sprintf(errListDownloads, err))
	}
	for _, d := range all {
		if ids != nil && !ids[d.ID] {
			continue
		}
		if !ident.owns(d) {
			continue
		}
		if err := fn(d); err != nil {
			log.Printf("transmission-rpc: %v", err)
			return failResp(err.Error())
		}
	}
	return successResp(nil)
}

// hashFromDownload resolves a Download's InfoHash to a metainfo.Hash.
func hashFromDownload(d downloads.Download) (metainfo.Hash, error) {
	var hh metainfo.Hash
	if err := hh.FromHexString(d.InfoHash); err != nil {
		return hh, fmt.Errorf("invalid infoHash %q: %w", d.InfoHash, err)
	}
	return hh, nil
}

func parseIDs(raw interface{}) map[int]bool {
	if raw == nil {
		return nil
	}
	switch v := raw.(type) {
	case float64:
		return map[int]bool{int(v): true}
	case []interface{}:
		set := make(map[int]bool, len(v))
		for _, e := range v {
			if n, ok := e.(float64); ok {
				set[int(n)] = true
			}
		}
		return set
	}
	return nil
}
