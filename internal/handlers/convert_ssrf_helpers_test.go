package handlers

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// convertTrusted is what the handler under test trusts; trustServer scopes it
// to one test.
var convertTrusted []string

func convertHandlerForTest() gin.HandlerFunc {
	return ConvertTorrentToMagnet(func() []string { return convertTrusted })
}

// trustServer puts srv's exact host:port on the handler's trusted list, the
// same way production trusts Jackett, so loopback test servers are reached
// through the REAL SSRF guard.
func trustServer(t *testing.T, srv *httptest.Server) {
	t.Helper()
	convertTrusted = []string{srv.Listener.Addr().String()}
	t.Cleanup(func() { convertTrusted = nil })
}

// resolveVia resolves target with a converter client that trusts only srv.
func resolveVia(srv *httptest.Server, target string) (*torrentResolution, *convertErr) {
	return resolveTorrentToMagnet(context.Background(), newConvertClient([]string{srv.Listener.Addr().String()}), target)
}

// resolveUntrusted resolves target with nothing trusted (public targets only).
func resolveUntrusted(target string) (*torrentResolution, *convertErr) {
	return resolveTorrentToMagnet(context.Background(), newConvertClient(nil), target)
}
