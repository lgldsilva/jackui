// Package driveplayback guards the playback of files this node holds as a
// Drive copy. While such a copy exists, playing the torrent file here needs
// access to the copy's destination, being an administrator, or a finished
// download of one's own, whichever source would answer the request: that
// depends on state that changes under it (the active handle, a shared HLS
// session, a cached thumbnail).
package driveplayback

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	artRoute  = "/api/stream/art/:hash"
	fileRoute = "/api/stream/:hash/:file"
	hlsPrefix = "/api/stream/hls/"

	errRefused     = "you do not have access to the Drive destination this file is played from"
	errUnavailable = "the access to this file could not be checked"

	// outageGrace is how many rechecks in a row may fail to reach the database
	// before an open response is cut. A refusal cuts at once.
	outageGrace = 2
)

// Config wires a Guard. DB, Streamer and Downloads are required.
type Config struct {
	DB        *sql.DB
	Streamer  *streamer.Streamer
	Downloads *downloads.Store
	// Access is the policy; nil reads the role from the users table.
	Access *access.Service
	// Edge: the rows of the shared database name paths of the primary, so a
	// copy counts only when its file exists here.
	Edge bool
}

// Guard is the middleware. Safe for concurrent use.
type Guard struct {
	Config
	grants   publicationintent.Authorizer
	drive    driveRoots
	recent   *memory
	presence *presence
	active   activeRows
}

// New returns a Guard; Run keeps what it knows of the Drive paths fresh.
func New(cfg Config) (*Guard, error) {
	if cfg.DB == nil || cfg.Streamer == nil || cfg.Downloads == nil {
		return nil, errors.New("driveplayback: a database, a streamer and the downloads store are required")
	}
	// No cache: a recheck must see a revocation at once.
	grants, err := publicationdrive.NewSQLAuthorizer(cfg.DB, 0)
	if err != nil {
		return nil, err
	}
	if acc := cfg.Access; acc != nil {
		grants.Policy = func(ctx context.Context, uid int64) (bool, error) { return acc.DriveAllowed(ctx, int(uid)) }
	}
	return &Guard{Config: cfg, grants: grants, recent: newMemory(), presence: newPresence(boundedfs.Default.Stat)}, nil
}

// Run learns the Drive paths now and then every interval, until ctx ends.
func (g *Guard) Run(ctx context.Context, interval time.Duration) {
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := g.drive.learn(ctx, g.DB); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "drive playback: could not read the Drive paths", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// target is the content a request asks for.
type target struct {
	hash   metainfo.Hash
	file   int
	art    bool // the picture of the whole torrent; file is meaningless
	hls    bool
	export bool
}

// Middleware refuses what the caller may not play, and keeps asking while the
// response is open. It must run after the access policy.
func (g *Guard) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		t, ok := targetOf(c)
		if !ok && c.FullPath() == fileRoute && c.Query("download") == "1" {
			t, ok = contentTarget(c)
			t.export = true
		}
		if !ok || t.art && g.artFromWeb(c.Request.Context(), t.hash) {
			c.Next()
			return
		}
		g.serve(c, t)
	}
}

// targetOf reads the request the way the handlers do. A parameter they refuse
// is left to them.
func targetOf(c *gin.Context) (target, bool) {
	if c.FullPath() == fileRoute && c.Query("download") == "1" {
		return target{}, false // exports need the destination grant itself
	}
	return contentTarget(c)
}

func contentTarget(c *gin.Context) (target, bool) {
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		return target{}, false
	}
	route := c.FullPath()
	hash, file := c.Param("hash"), c.Param("file")
	switch {
	case strings.HasPrefix(route, "/api/preview/"):
		// A preview with both sources reads the torrent, not the mount.
		hash, file = c.Query("hash"), c.Query("idx")
	case !strings.HasPrefix(route, "/api/stream/") && !strings.HasPrefix(route, "/api/subtitles/auto/"):
		return target{}, false
	}
	t := target{art: route == artRoute, hls: strings.HasPrefix(route, hlsPrefix)}
	if t.hash.FromHexString(hash) != nil {
		return target{}, false
	}
	if t.art {
		return t, true
	}
	var err error
	t.file, err = strconv.Atoi(file)
	return t, err == nil
}

// artFromWeb: a poster found outside the torrent is nobody's. No answer reads
// as a picture of the torrent: it may just not have been readable now.
func (g *Guard) artFromWeb(ctx context.Context, hash metainfo.Hash) bool {
	art := g.Streamer.MetadataCache().GetArt(ctx, hash.HexString())
	return art != nil && art.Source != "torrent" && art.Source != "frame"
}

func (g *Guard) serve(c *gin.Context, t target) {
	claims, ok := auth.ClaimsFromCtx(c)
	if !ok {
		refuse(c, t)
		return
	}
	ctx := c.Request.Context()
	var copies []driveCopy
	var err error
	if t.export {
		copies, err = g.exportCopies(ctx, t, claims.UserID)
	} else {
		copies, err = g.copiesOf(ctx, t)
	}
	if err != nil {
		unavailable(c, err)
		return
	}
	if len(copies) == 0 {
		c.Next()
		return
	}
	q := question{user: claims.UserID, target: t, copies: copies}
	allowed, err := g.allowed(ctx, q, !g.Edge)
	switch {
	case err != nil:
		unavailable(c, err)
		return
	case !allowed:
		refuse(c, t)
		return
	}
	if t.hls {
		// A session outlives the copy it was made from, and dies after five
		// idle minutes: remembering it from each request always lasts longer.
		g.recent.renew(t)
	}
	if access.WatchPlayback(c, g.recheck(q)) {
		c.Next()
		return
	}
	c.Abort()
}

// recheck asks again about the copies found at the start: the seed row going
// away does not free the response.
func (g *Guard) recheck(q question) func(context.Context) bool {
	first, outages := true, 0
	return func(ctx context.Context) bool {
		if first {
			first = false
			return true // just answered
		}
		allowed, err := g.allowed(ctx, q, !g.Edge)
		if err != nil {
			outages++
			return outages <= outageGrace
		}
		outages = 0
		return allowed
	}
}

func refuse(c *gin.Context, t target) {
	c.Header("Cache-Control", "private, no-store")
	if t.art {
		c.AbortWithStatus(http.StatusNoContent) // no picture: the card shows its own
		return
	}
	c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": errRefused})
}

func unavailable(c *gin.Context, err error) {
	slog.WarnContext(c.Request.Context(), "drive playback: access not checked", "err", err)
	c.Header("Cache-Control", "private, no-store")
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": errUnavailable})
}
