package handlers

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// Wiring for the SEC-2 tests against the pre-fix API: the converter has no
// trust list yet, so a test server is reached through the permissive swap.

func convertHandlerForTest() gin.HandlerFunc { return ConvertTorrentToMagnet() }

func trustServer(t *testing.T, _ *httptest.Server) {
	t.Helper()
	withLoopbackClient(t)
}
