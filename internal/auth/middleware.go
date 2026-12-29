package auth

import (
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
)

const (
	ctxUserKey   = "auth.user"
	ctxClaimsKey = "auth.claims"
)

// Stable machine-readable codes for auth rejections (#201 item 2): native
// clients branch on `code`, never on the prose message.
const (
	AuthCodeMissingToken = "AUTH_TOKEN_MISSING"
	AuthCodeInvalidToken = "AUTH_TOKEN_INVALID"
	AuthCodeWrongScope   = "AUTH_TOKEN_SCOPE"
)

// logReject records a 401 with the caller identity so "who is calling wrong"
// is greppable in the structured log instead of having to be reverse-engineered
// from the gin access log (the bug that motivated this: an unauthenticated
// frontend probe 401'd on every SearchPage mount, invisible there).
// The token itself is NEVER logged — only method/path/ip/reason.
func logReject(c *gin.Context, reason string) {
	slog.Warn("auth: rejected request",
		"reason", httpshared.SanitizeForLog(reason),
		"method", httpshared.SanitizeForLog(c.Request.Method),
		"path", httpshared.SanitizeForLog(c.Request.URL.Path),
		"ip", httpshared.SanitizeForLog(c.ClientIP()),
	)
}

// Required is the Gin middleware that rejects requests without a valid Bearer token.
// On success, the parsed Claims are attached to the context and available via FromCtx.
// Media tokens (scope="media") are only valid on media routes called via
// ?token=; rejected here even when the signature is valid.
func Required(tm *TokenManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := extractToken(c)
		if raw == "" {
			logReject(c, "missing access token")
			httpshared.RespondErrorMessageFields(c, http.StatusUnauthorized, "missing access token",
				gin.H{httpshared.CodeField: AuthCodeMissingToken})
			// Abort, not just return: without it the group handler still runs and
			// appends its own JSON object, making the body invalid JSON (#286).
			c.Abort()
			return
		}
		claims, err := tm.ParseAccess(raw)
		if err != nil {
			logReject(c, "invalid or expired token")
			httpshared.RespondErrorMessageFields(c, http.StatusUnauthorized, "invalid or expired token",
				gin.H{httpshared.CodeField: AuthCodeInvalidToken})
			c.Abort()
			return
		}
		if claims.Scope == ScopeMedia && !mediaTokenAllowed(c) {
			logReject(c, "media token outside media route")
			httpshared.RespondErrorMessageFields(c, http.StatusUnauthorized, "media token not accepted here",
				gin.H{httpshared.CodeField: AuthCodeWrongScope})
			c.Abort()
			return
		}
		c.Set(ctxClaimsKey, claims)
		c.Next()
	}
}

// Optional attaches claims if a valid token is present but never blocks.
// Useful for endpoints where behavior changes based on auth state (e.g., admin sees more).
// Applies the same scope gate as Required to prevent silent privilege
// escalation via a media token on sensitive routes.
func Optional(tm *TokenManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := extractToken(c)
		if raw != "" {
			if claims, err := tm.ParseAccess(raw); err == nil {
				if claims.Scope == ScopeMedia && !mediaTokenAllowed(c) {
					c.Next()
					return
				}
				c.Set(ctxClaimsKey, claims)
			}
		}
		c.Next()
	}
}

// mediaTokenAllowed is true only for safe, headerless media reads (GET/HEAD on
// isMediaPath). A leaked media JWT in an M3U / copied URL must not authorize
// DELETE /api/local/file, stream cache wipes, or other mutating stream routes
// that share the same path prefixes.
func mediaTokenAllowed(c *gin.Context) bool {
	if !isMediaPath(c.Request.URL.Path) {
		return false
	}
	switch c.Request.Method {
	case http.MethodGet, http.MethodHead:
		return true
	default:
		return false
	}
}

// InteractiveAdmin excludes paired devices even when the access policy is off.
func (c *Claims) InteractiveAdmin() bool {
	return c != nil && c.Role == RoleAdmin && c.AMR != AMRDevice
}

// AdminOnly aborts with 403 unless the request was authenticated as an admin
// through an interactive login — a paired-device token (amr=device) never
// reaches the admin surface, even for an admin account.
// Must be chained after Required.
func AdminOnly() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := ClaimsFromCtx(c)
		if !ok || !claims.InteractiveAdmin() {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "admin only"})
			return
		}
		c.Next()
	}
}

// guestViewerPath matches the player's viewer-lease route ONLY for a real
// 40-hex infohash — a plain "/viewer" suffix check would also match
// DELETE /api/stream/favorite/viewer (a favourite named "viewer").
var guestViewerPath = regexp.MustCompile(`^/api/stream/[0-9a-fA-F]{40}/viewer$`)

// guestStreamAllowed lists the ONLY mutating /api/stream endpoints a guest may
// call — the ones playback itself needs. Everything else under /api/stream
// (cache clear, torrent drop, favourites, folders, import, limits,
// pause/resume, priority) is destructive or global and stays blocked for a
// read-only role. A bare prefix exception here once let guests wipe the whole
// piece cache and delete shared favourites.
func guestStreamAllowed(method, path string) bool {
	switch method {
	case http.MethodPost:
		return path == "/api/stream/playback" || path == "/api/local/playback" ||
			path == "/api/stream/add" ||
			path == "/api/stream/add-file" ||
			strings.HasPrefix(path, "/api/stream/prefetch/") ||
			(strings.HasPrefix(path, "/api/stream/art/") && strings.HasSuffix(path, "/resolve")) ||
			guestViewerPath.MatchString(path)
	case http.MethodDelete:
		// Closing the viewer lease on player exit.
		return guestViewerPath.MatchString(path)
	default:
		return false
	}
}

// guestAuthSelfAllowed lists the self-service account endpoints a guest may
// call with mutating methods: own password/email, own sessions and the media
// token playback needs. Exact paths only — /api/auth/users* (admin surface)
// must stay blocked, and AdminOnly remains the second fence there anyway.
func guestAuthSelfAllowed(method, path string) bool {
	switch method {
	case http.MethodPost:
		return path == "/api/auth/password" ||
			path == "/api/auth/email" ||
			path == "/api/auth/sessions" ||
			path == "/api/auth/sessions/revoke-others" ||
			path == "/api/auth/media-token" ||
			// Pairing a TV to the guest's own account + managing own devices.
			path == "/api/auth/device/approve" ||
			isOneSegmentUnder(path, "/api/auth/devices/", "/pin")
	case http.MethodDelete:
		// DELETE /api/auth/sessions/:id and /api/auth/devices/:id — exactly one
		// extra segment, so nothing nested deeper (or under another root) can
		// ride this exception.
		return isOneSegmentUnder(path, "/api/auth/sessions/", "") ||
			isOneSegmentUnder(path, "/api/auth/devices/", "")
	default:
		return false
	}
}

// isOneSegmentUnder reports whether path is prefix + ONE non-empty segment +
// suffix (e.g. "/api/auth/devices/" + "12" + "/pin").
func isOneSegmentUnder(path, prefix, suffix string) bool {
	rest, ok := strings.CutPrefix(path, prefix)
	if !ok {
		return false
	}
	rest, ok = strings.CutSuffix(rest, suffix)
	return ok && rest != "" && !strings.Contains(rest, "/")
}

// GuestRestrict blocks mutating methods (POST, DELETE, PUT, PATCH) for guests.
// Playback-only mutations under /api/stream are allowlisted via
// guestStreamAllowed; self-service account management via guestAuthSelfAllowed.
// /api/local/file is NOT exempt: its only mutating method
// is DELETE (LocalDelete), which a read-only guest must never reach. GET on any
// media route is already unaffected (it isn't a mutating method).
func GuestRestrict() gin.HandlerFunc {
	return func(c *gin.Context) {
		claims, ok := ClaimsFromCtx(c)
		if !ok {
			c.Next()
			return
		}
		if claims.Role == RoleGuest {
			method := c.Request.Method
			if method == http.MethodPost || method == http.MethodDelete || method == http.MethodPut || method == http.MethodPatch {
				if c.GetBool("auth.guestResume") || guestStreamAllowed(method, c.Request.URL.Path) || guestAuthSelfAllowed(method, c.Request.URL.Path) {
					c.Next()
					return
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "guests are not allowed to modify resources"})
				return
			}
		}
		c.Next()
	}
}

// SetClaims replaces the request's claims. The access policy uses it to narrow
// the token's profile to the one in force (a demoted or admin-blocked account
// stops being treated as admin by every handler that reads the claims).
func SetClaims(c *gin.Context, claims *Claims) {
	c.Set(ctxClaimsKey, claims)
}

// ClaimsFromCtx retrieves the authenticated Claims previously attached by Required/Optional.
func ClaimsFromCtx(c *gin.Context) (*Claims, bool) {
	v, ok := c.Get(ctxClaimsKey)
	if !ok {
		return nil, false
	}
	claims, ok := v.(*Claims)
	return claims, ok
}

// UserIDFromCtx returns (userID, isAdmin, isAuthenticated). Use in handlers that filter by ownership.
func UserIDFromCtx(c *gin.Context) (int, bool, bool) {
	claims, ok := ClaimsFromCtx(c)
	if !ok {
		return 0, false, false
	}
	return claims.UserID, claims.Role == RoleAdmin, true
}

// UserKey is a stable per-user key ("u<id>") for per-user resource accounting
// (HLS session caps, viewer leases). Auth disabled → "u0" for everyone.
func UserKey(c *gin.Context) string {
	uid, _, _ := UserIDFromCtx(c)
	return "u" + strconv.Itoa(uid)
}

func extractToken(c *gin.Context) string {
	auth := c.GetHeader(HeaderAuthorization)
	if strings.HasPrefix(auth, BearerPrefix) {
		return strings.TrimPrefix(auth, BearerPrefix)
	}
	// Fallback: ?token=... in query — ONLY for media routes, where the element
	// loading the URL (<video src>/<track src>/<img>) can't set an Authorization
	// header. Everywhere else the JS client sends the header, so accepting the
	// token in the query there only widened the leak surface (it lands in the
	// gin access log and in downloaded .m3u files for sensitive endpoints like
	// /api/config and /api/download). Restrict it to /api/stream/*.
	if t := c.Query("token"); t != "" && isMediaPath(c.Request.URL.Path) {
		return t
	}
	return ""
}

// IsMediaPath reports whether path accepts a ?token= credential.
func IsMediaPath(path string) bool { return isMediaPath(path) }

// isMediaPath matches the routes loaded by browser primitives that CAN'T set an
// Authorization header, so they genuinely need the ?token= fallback:
//   - /api/stream/*            <video>/<track>/<img>: file, HLS, subtrack, thumb, art
//   - /api/subtitles/download/* external (OpenSubtitles) VTT loaded via <track>
//   - /api/local/file          local-filesystem file served to <video>
//   - /api/local/thumb         local-file frame preview loaded via <img>
//   - /api/local/audio/cover   embedded album art loaded via <img>
//   - /api/local/hls/*         local-file HLS playlist + segments served to <video>
//   - /api/local/sidecar       local-file sidecar (.srt/.vtt) read by <track>
//   - /api/local/subtrack      local-file embedded subtitle extracted to VTT for <track>
//   - /api/search/stream       EventSource (SSE) search — EventSource has no way
//     to set headers, so the token must ride the query.
//   - /api/preview/*           universal viewer: comic pages, EPUB chapter
//     iframes and archive-inner images load via
//     <img>/<iframe>, headerless by nature.
//
// Exception: GET /api/stream/:h/:f/subtitles/auto (the auto-status kick
// endpoint) is NOT a media path. It kicks OpenSubtitles fetches and reads
// fetch state; the poller calls it with the Bearer header, so a leaked
// media-scope ?token= (minted for <video>/M3U/copied URLs) must not be able
// to burn API quota through it.
func isMediaPath(path string) bool {
	if strings.HasPrefix(path, "/api/stream/") {
		return !strings.HasSuffix(path, "/subtitles/auto")
	}
	return isOneSegmentUnder(path, "/api/shares/", "/media") ||
		isOneSegmentUnder(path, "/api/publication/intents/", "/file") ||
		strings.HasPrefix(path, "/api/preview/") ||
		strings.HasPrefix(path, "/api/subtitles/download/") ||
		strings.HasPrefix(path, "/api/local/file") ||
		strings.HasPrefix(path, "/api/local/thumb") ||
		strings.HasPrefix(path, "/api/local/audio/cover") ||
		strings.HasPrefix(path, "/api/local/hls/") ||
		strings.HasPrefix(path, "/api/local/sidecar") ||
		strings.HasPrefix(path, "/api/local/subtrack") ||
		strings.HasPrefix(path, "/api/search/stream")
}
