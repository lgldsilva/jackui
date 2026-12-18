package main

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/gluetun"
)

// Matching ports do not prove external reachability. The edge relays
// /downloads/* to the primary that owns background transfers.
func peerStatus(control string, listen func() int) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		port := listen()
		result := gin.H{"listen": port, "vpn": "off"}
		if control != "" {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
			defer cancel()
			result["vpn"] = "unknown"
			if p, err := gluetun.ForwardedPort(ctx, control); err == nil && p <= 65535 {
				result["forwarded"] = p
				result["vpn"] = "mismatch"
				if port == p {
					result["vpn"] = "aligned"
				}
			}
		}
		c.JSON(http.StatusOK, result)
	}
}
