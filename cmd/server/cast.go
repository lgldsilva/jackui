package main

// Wiring of "play on a TV" (docs/TV_CAST.md): JACKUI_CAST_* on an
// authenticated primary. Off by default, and a bad setting only turns it off.

import (
	"context"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/cast"
	"github.com/lgldsilva/jackui/internal/handlers"
)

type castApp struct {
	api   *handlers.Cast
	media net.Addr // where the media port listens
}

func initCast(deps *appDeps) {
	if !deps.cfg.Cast.Enabled {
		return
	}
	switch {
	case deps.cfg.IsEdge():
		log.Printf("Play on TV: disabled on edge node (only the primary runs it)")
		return
	case !deps.cfg.Auth.Enabled || deps.access == nil || deps.streamSrv == nil || deps.db == nil:
		log.Printf("Play on TV: needs auth and the torrent client; disabled")
		return
	}
	network, err := deps.cfg.Cast.Network()
	if err != nil {
		log.Printf("Play on TV: %v; disabled", err)
		return
	}
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp4", network.Listen)
	if err != nil {
		log.Printf("Play on TV: media port: %v; disabled", err)
		return
	}
	api := &handlers.Cast{
		Store: cast.NewStore(deps.db), Client: cast.NewClient(network.Subnet, network.Self), Access: deps.access,
		Content: handlers.CastContent{Streamer: deps.streamSrv, Downloads: deps.downloadsStore, HLS: deps.hlsMgr, Drive: drivePlayback(deps)},
	}
	if deps.subtitlesAuto != nil {
		api.Content.Fetcher = deps.subtitlesAuto // never a typed-nil interface
	}
	if deps.subtitleClient != nil {
		api.Subtitle = deps.subtitleClient.Download
	}
	api.Manager = cast.New(cast.Config{Client: api.Client, MediaURL: network.MediaURL, Content: api.Content, Allowed: api.Allowed, Moved: api.Store.Relocate})
	srv := &http.Server{Handler: api.Manager, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	go func() { _ = srv.Serve(ln) }() // ends with the cleanup's Close
	deps.addCleanup(func() {
		api.Manager.Close()
		_ = srv.Close()
	})
	deps.cast = &castApp{api: api, media: ln.Addr()}
	log.Printf("Play on TV: media port on %s, TVs in %s", ln.Addr(), network.Subnet)
}

// registerCastRoutes always answers the two lists, so clients can tell that
// the feature is off; the rest exists only where it is on.
func registerCastRoutes(api, adminAPI *gin.RouterGroup, deps *appDeps) {
	var h *handlers.Cast
	if deps.cast != nil {
		h = deps.cast.api
	}
	api.GET("/cast/devices", handlers.CastDevices(h))
	adminAPI.GET("/admin/cast/devices", handlers.CastAdminList(h))
	if h == nil {
		return
	}
	api.POST("/cast/sessions", handlers.CastStart(h))
	api.GET("/cast/sessions/:id", handlers.CastGet(h))
	api.POST("/cast/sessions/:id/command", handlers.CastCommand(h))
	api.DELETE("/cast/sessions/:id", handlers.CastStop(h))
	adminAPI.POST("/admin/cast/devices", handlers.CastAdminSave(h))
	adminAPI.PUT("/admin/cast/devices/:id", handlers.CastAdminSave(h))
	adminAPI.DELETE("/admin/cast/devices/:id", handlers.CastAdminDelete(h))
}
