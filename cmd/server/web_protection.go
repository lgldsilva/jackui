package main

import (
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/edgeproxy"
	"github.com/lgldsilva/jackui/internal/middleware"
)

// webProtection maps the configuration onto the browser-facing middleware.
func webProtection(deps *appDeps) []gin.HandlerFunc {
	return middleware.WebProtection{
		BaseURL:        deps.cfg.BaseURL,
		AllowedOrigins: deps.cfg.Web.AllowedOrigins,
		AllowedHosts:   deps.cfg.Web.AllowedHosts,
		FrameAncestors: deps.cfg.Web.FrameAncestors,
		TrustedProxies: deps.cfg.TrustedProxies,
		OriginCheckOff: deps.cfg.Web.OriginCheckOff,
		RelayHeader:    edgeproxy.HeaderForwardedBy,
		IsMediaPath:    auth.IsMediaPath,
		MediaTokens:    deps.tokenMgr != nil,
	}.Handlers()
}
