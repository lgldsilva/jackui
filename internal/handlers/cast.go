package handlers

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/cast"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/middleware"
)

// Cast is "play on a TV" (docs/TV_CAST.md). A nil *Cast answers that the
// feature is off.
type Cast struct {
	Manager *cast.Manager
	Store   *cast.Store
	Client  *cast.Client
	Content CastContent
	Access  *access.Service
	// Subtitle downloads an OpenSubtitles file as WebVTT.
	Subtitle func(fileID string) ([]byte, error)
}

// Allowed is the double check of a session, repeated while it lasts: the
// content, a private Drive copy of it included, and the TV.
func (h *Cast) Allowed(ctx context.Context, claims *auth.Claims, device int64, hash string, files []int) (bool, error) {
	role, ok, err := h.Access.CastAllowed(ctx, claims, hash)
	if err != nil || !ok {
		return false, err
	}
	for _, file := range files {
		if ok, err := h.Content.mayPlay(ctx, claims.UserID, hash, file, false); err != nil || !ok {
			return false, err
		}
	}
	return h.Store.Granted(ctx, device, claims.UserID, role == auth.RoleAdmin)
}

type castDevice struct {
	ID      int64      `json:"id"`
	Name    string     `json:"name"`
	Busy    bool       `json:"busy"`
	Session *cast.View `json:"session,omitempty"`
	Mine    bool       `json:"mine"` // the session is the caller's; an admin also sees the others
}

// CastDevices handles GET /api/cast/devices: the TVs the caller may use.
func CastDevices(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := auth.ClaimsFromCtx(c)
		if h == nil || !ok {
			c.JSON(http.StatusOK, gin.H{"enabled": false, "devices": []castDevice{}})
			return
		}
		all, err := h.Store.List(c.Request.Context())
		if err != nil {
			castFailed(c, err)
			return
		}
		list := []castDevice{}
		for _, d := range all {
			if !claims.InteractiveAdmin() && !slices.Contains(d.Users, claims.UserID) {
				continue
			}
			v := castDevice{ID: d.ID, Name: d.Name}
			v.Busy, v.Session, v.Mine = h.Manager.Busy(d.Host, claims)
			list = append(list, v)
		}
		c.JSON(http.StatusOK, gin.H{"enabled": true, "devices": list})
	}
}

type castStartBody struct {
	DeviceID  int64   `json:"deviceId"`
	InfoHash  string  `json:"infoHash"`
	FileIndex int     `json:"fileIndex"`
	Position  float64 `json:"position"`
	// At most one: a subtitle file of the torrent, or an OpenSubtitles file.
	SidecarIndex     *int   `json:"sidecarIndex"`
	SubtitleFileID   string `json:"subtitleFileId"`
	SubtitleOffsetMs int    `json:"subtitleOffsetMs"`
}

// maxCastPosition refuses positions no film reaches.
const maxCastPosition = 48 * 3600

func validCastPosition(p float64) bool {
	return !math.IsNaN(p) && p >= 0 && p <= maxCastPosition
}

// maxCastSubtitleOffsetMs bounds a subtitle shift to the same span.
const maxCastSubtitleOffsetMs = 48 * 3600 * 1000

func validCastSubtitleOffset(ms int) bool {
	return ms >= -maxCastSubtitleOffsetMs && ms <= maxCastSubtitleOffsetMs
}

// castStartTimeout bounds reading the subtitle and the file's metadata.
const castStartTimeout = 20 * time.Second

// CastStart handles POST /api/cast/sessions; 202 with the session, which the
// client then follows.
func CastStart(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body castStartBody
		if err := c.ShouldBindJSON(&body); err != nil || body.FileIndex < 0 || !validCastPosition(body.Position) || !validCastSubtitleOffset(body.SubtitleOffsetMs) {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid request")
			return
		}
		hash, err := parseHash(body.InfoHash)
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid info hash")
			return
		}
		if middleware.IsIncognito(c) {
			castRefused(c, http.StatusForbidden, "incognito", "not available in incognito mode")
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), castStartTimeout)
		defer cancel()
		req, err := h.request(ctx, c, body, hash.HexString())
		if err != nil {
			castFailed(c, err)
			return
		}
		view, err := h.Manager.Start(ctx, req)
		if err != nil {
			castFailed(c, err)
			return
		}
		c.JSON(http.StatusAccepted, view)
	}
}

var errCastForbidden = cast.ErrForbidden

// request checks both permissions and gathers what the session needs.
func (h *Cast) request(ctx context.Context, c *gin.Context, body castStartBody, hash string) (cast.Request, error) {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok || !access.TorrentAllowed(c, hash) {
		return cast.Request{}, errCastForbidden
	}
	allowed, err := h.Allowed(ctx, claims, body.DeviceID, hash, []int{body.FileIndex})
	if err != nil {
		return cast.Request{}, err
	}
	if !allowed {
		return cast.Request{}, errCastForbidden
	}
	device, err := h.Store.Get(ctx, body.DeviceID)
	if err != nil {
		return cast.Request{}, err
	}
	sub, cleared, err := h.subtitle(ctx, claims.UserID, hash, body)
	if err != nil {
		slog.WarnContext(ctx, "cast: subtitle unavailable", "err", strconv.Quote(err.Error()))
		return cast.Request{}, errCastSubtitle
	}
	owner := *claims
	return cast.Request{Claims: &owner, Device: device, LookupDevice: h.Store.Get, Hash: hash, File: body.FileIndex, Position: body.Position, Subtitle: sub, Sidecar: body.SidecarIndex, SubtitleCleared: cleared}, nil
}

var openSubtitlesID = regexp.MustCompile(`^\d{1,20}$`)

func (h *Cast) subtitle(ctx context.Context, userID int, hash string, body castStartBody) ([]byte, bool, error) {
	switch {
	case body.SidecarIndex != nil:
		return h.Content.castSidecar(ctx, userID, hash, *body.SidecarIndex, body.SubtitleOffsetMs)
	case body.SubtitleFileID == "":
		return nil, false, nil
	case h.Subtitle == nil || !openSubtitlesID.MatchString(body.SubtitleFileID):
		return nil, false, errCastSubtitle
	}
	raw, err := h.Subtitle(body.SubtitleFileID)
	if err != nil {
		return nil, false, err
	}
	return castSubtitleSRT(raw, body.SubtitleOffsetMs)
}

func castSubtitleSRT(raw []byte, offsetMs int) ([]byte, bool, error) {
	srt, cleared := cast.ToSRTResult(raw, offsetMs)
	if srt == nil && !cleared {
		return nil, false, errCastSubtitle
	}
	return srt, cleared, nil
}

// castSession runs fn for the session in the path, as its owner or an admin.
func castSession(c *gin.Context, fn func(id string, claims *auth.Claims) error) bool {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok {
		castFailed(c, errCastForbidden)
		return false
	}
	if err := fn(c.Param("id"), claims); err != nil {
		castFailed(c, err)
		return false
	}
	return true
}

// CastGet handles GET /api/cast/sessions/:id.
func CastGet(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		castSession(c, func(id string, claims *auth.Claims) error {
			view, err := h.Manager.Get(id, claims)
			if err == nil {
				c.JSON(http.StatusOK, view)
			}
			return err
		})
	}
}

// CastCommand handles POST /api/cast/sessions/:id/command {action, position}.
// 202: the TV obeys (or not) shortly after, and the session tells.
func CastCommand(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Action   string  `json:"action"`
			Position float64 `json:"position"`
		}
		if err := c.ShouldBindJSON(&body); err != nil || !validCastPosition(body.Position) {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid request")
			return
		}
		if castSession(c, func(id string, claims *auth.Claims) error {
			return h.Manager.Command(id, claims, body.Action, body.Position)
		}) {
			c.JSON(http.StatusAccepted, gin.H{"message": "sent"})
		}
	}
}

// CastStop handles DELETE /api/cast/sessions/:id.
func CastStop(h *Cast) gin.HandlerFunc {
	return func(c *gin.Context) {
		if castSession(c, h.Manager.Stop) {
			c.JSON(http.StatusAccepted, gin.H{"message": "stopping"})
		}
	}
}

// castErrors maps what a client can act on to a status and a stable code.
var castErrors = []struct {
	err    error
	status int
	code   string
}{
	{errCastForbidden, http.StatusForbidden, "forbidden"},
	{errCastSubtitle, http.StatusUnprocessableEntity, "subtitle"},
	{cast.ErrBusy, http.StatusConflict, "busy"},
	{cast.ErrPendingOrder, http.StatusConflict, "pending"},
	{cast.ErrFormat, http.StatusUnprocessableEntity, "format"},
	{cast.ErrContent, http.StatusNotFound, "content"},
	{cast.ErrNoSession, http.StatusNotFound, "session"},
	{cast.ErrNoDevice, http.StatusNotFound, "device"},
	{cast.ErrBadCommand, http.StatusBadRequest, "command"},
	{cast.ErrClosed, http.StatusServiceUnavailable, "closing"},
	{cast.ErrAddress, http.StatusBadRequest, "address"},
	{cast.ErrNotRenderer, http.StatusUnprocessableEntity, "not_renderer"},
	{cast.ErrUnreachable, http.StatusBadGateway, "unreachable"},
	{cast.ErrDuplicate, http.StatusConflict, "duplicate"},
	{cast.ErrChanged, http.StatusConflict, "changed"},
	{cast.ErrNoUser, http.StatusBadRequest, "user"},
}

func castFailed(c *gin.Context, err error) {
	for _, e := range castErrors {
		if errors.Is(err, e.err) {
			castRefused(c, e.status, e.code, e.err.Error())
			return
		}
	}
	slog.ErrorContext(c.Request.Context(), "cast: request failed", "err", strconv.Quote(err.Error()))
	castRefused(c, http.StatusInternalServerError, "internal", "the TV request failed")
}

func castRefused(c *gin.Context, status int, code, message string) {
	httpshared.RespondErrorMessageFields(c, status, message, gin.H{"code": code})
}

func lowerExt(name string) string { return strings.ToLower(path.Ext(name)) }
