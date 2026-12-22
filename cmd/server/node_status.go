package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/metrics"
	"github.com/lgldsilva/jackui/internal/nodestatus"
	"github.com/lgldsilva/jackui/internal/streamer"
)

type byteRates struct {
	Down int64 `json:"down"`
	Up   int64 `json:"up"`
}

// nodeStatusView is what the transfers footer shows to anyone with downloads:
// figures and states only, never a path, an address or a port.
type nodeStatusView struct {
	nodestatus.Status
	// Session is the payload moved since the server started.
	Session byteRates `json:"session"`
	// Limits are the caps in force in bytes/s, 0 = unlimited.
	Limits byteRates `json:"limits"`
}

// newNodeProbe watches the disk completed downloads go to, or the piece cache
// when no such directory is configured.
func newNodeProbe(deps *appDeps) *nodestatus.Probe {
	dir := deps.cfg.Stream.DownloadDir
	if dir == "" {
		dir = deps.streamCfg.DataDir
	}
	return nodestatus.New(deps.streamSrv, dir, os.Getenv("JACKUI_GLUETUN_CONTROL_URL"))
}

// registerNodeStatus shares one probe between the footer and the scrape. The
// edge relays /downloads/* to the primary, so it only exports its own metrics.
func registerNodeStatus(api *gin.RouterGroup, deps *appDeps) {
	probe := newNodeProbe(deps)
	if err := metrics.RegisterNodeStatus(probe.Status); err != nil {
		log.Printf("[WARN] metrics: node status not exported: %v", err)
	}
	if !deps.cfg.IsEdge() {
		api.GET("/downloads/node-status", nodeStatus(deps, probe))
	}
}

func nodeStatus(deps *appDeps, probe *nodestatus.Probe) gin.HandlerFunc {
	return func(c *gin.Context) {
		v := nodeStatusView{Status: probe.Status()}
		v.Session.Down, v.Session.Up = deps.streamSrv.SessionTotals()
		b := streamer.ResolveBandwidth(deps.cfg.StreamSnapshot(), time.Now())
		v.Limits = byteRates{Down: b.Down, Up: b.Up}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, v)
	}
}
