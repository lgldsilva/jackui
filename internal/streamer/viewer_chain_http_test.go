package streamer_test

// HTTP-level integration test for the viewer-lease chain, using the REAL
// handlers (StreamViewerOpen / StreamViewerClose / StreamActive) against a
// bare NewForTesting streamer — no network, no listener, no goroutines of our
// own: every request goes through httptest.NewRecorder + engine.ServeHTTP on
// the test goroutine, so the synctest fake clock stays deterministic. The
// torrent handle comes from streamer.NewTestTorrent, whose client lives in
// real time OUTSIDE the bubble (the drop path calls t.Drop(); see the comment
// atop viewer_grace_rearm_test.go).
//
// Wait bounds are LITERAL constants for the DEFAULT 60s window
// (max(configured, 60s) — the read guard floor), never the code's own
// stopAfter(): a regression that shrinks the window must fail these tests.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// chainWindow is the DEFAULT grace window: stream.stop_after_seconds unset →
// the 60s read-guard floor. Literal, not derived from the code.
const chainWindow = 60 * time.Second

// newViewerEngine registers ONLY the three real handlers of the lease chain.
// No middleware: with auth off every caller is user "u0", so leases are told
// apart by their ?playback= id — exactly like two tabs of one user.
func newViewerEngine(s *streamer.Streamer) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/:hash/viewer", handlers.StreamViewerOpen(s))
	r.DELETE("/api/stream/:hash/viewer", handlers.StreamViewerClose(s, nil))
	r.GET("/api/stream/active", handlers.StreamActive(s, nil))
	return r
}

// doReq issues one request through the engine with no listener and no
// goroutines — everything stays on the test goroutine.
func doReq(r *gin.Engine, method, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// openViewer POSTs the viewer lease (?playback=…) and requires the
// documented 200 {"message":"viewing"}.
func openViewer(t *testing.T, r *gin.Engine, h metainfo.Hash, playback string) {
	t.Helper()
	w := doReq(r, http.MethodPost, "/api/stream/"+h.HexString()+"/viewer?playback="+playback)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/stream/%s/viewer?playback=%s = %d %s",
			h.HexString(), playback, w.Code, w.Body)
	}
}

// closeViewer DELETEs the viewer lease (?playback=…) and requires the
// documented 200 {"message":"released"} (the handler never signals errors).
func closeViewer(t *testing.T, r *gin.Engine, h metainfo.Hash, playback string) {
	t.Helper()
	w := doReq(r, http.MethodDelete, "/api/stream/"+h.HexString()+"/viewer?playback="+playback)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE /api/stream/%s/viewer?playback=%s = %d %s",
			h.HexString(), playback, w.Code, w.Body)
	}
}

// activeHashes decodes GET /api/stream/active into the set of listed hashes
// (TorrentInfo carries the info hash under the "infoHash" json tag).
func activeHashes(t *testing.T, r *gin.Engine) map[string]bool {
	t.Helper()
	w := doReq(r, http.MethodGet, "/api/stream/active")
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/stream/active = %d %s", w.Code, w.Body)
	}
	var infos []struct {
		InfoHash string `json:"infoHash"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &infos); err != nil {
		t.Fatalf("decode /api/stream/active: %v (body %s)", err, w.Body)
	}
	set := make(map[string]bool, len(infos))
	for _, i := range infos {
		set[i.InfoHash] = true
	}
	return set
}

func activeListed(t *testing.T, r *gin.Engine, hex string) bool {
	t.Helper()
	return activeHashes(t, r)[hex]
}

// TestViewerChain_HTTP_LastViewerReleaseDropsStreamOnlyTorrent is the user's
// symptom end to end: play a search result, close the player → the torrent
// must linger only for the grace window (60s default) and then be dropped
// without any manual call.
func TestViewerChain_HTTP_LastViewerReleaseDropsStreamOnlyTorrent(t *testing.T) {
	tor := streamer.NewTestTorrent(t) // real-time client, OUTSIDE the bubble
	synctest.Test(t, func(t *testing.T) {
		s := streamer.NewForTesting()
		h := tor.InfoHash() // the listing reports the torrent's OWN hash
		streamer.RegisterChainFixture(s, h, tor)
		r := newViewerEngine(s)
		hex := h.HexString()

		openViewer(t, r, h, "id-1")
		if !activeListed(t, r, hex) {
			t.Fatal("active torrent with an open viewer lease is not listed")
		}

		closeViewer(t, r, h, "id-1")
		if !activeListed(t, r, hex) {
			t.Fatal("torrent must still be listed right after the release")
		}

		// 59s in — the grace window is running: still listed.
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if !activeListed(t, r, hex) {
			t.Fatal("torrent dropped 59s after the release, inside the 60s window")
		}

		// 61s — past the default window: dropped with no manual call.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if activeListed(t, r, hex) {
			t.Fatal("torrent still listed 61s after the last viewer left")
		}
	})
}

// TestViewerChain_HTTP_SecondViewerKeepsTheTorrentPastTheWindow: closing one
// of two players must not drop the torrent; only the LAST release does.
func TestViewerChain_HTTP_SecondViewerKeepsTheTorrentPastTheWindow(t *testing.T) {
	tor := streamer.NewTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := streamer.NewForTesting()
		h := tor.InfoHash()
		streamer.RegisterChainFixture(s, h, tor)
		r := newViewerEngine(s)
		hex := h.HexString()

		openViewer(t, r, h, "id-1")
		openViewer(t, r, h, "id-2")

		closeViewer(t, r, h, "id-1")
		time.Sleep(chainWindow + time.Second)
		synctest.Wait()
		if !activeListed(t, r, hex) {
			t.Fatal("second viewer's lease must keep the torrent past the window")
		}

		closeViewer(t, r, h, "id-2")
		time.Sleep(chainWindow + time.Second)
		synctest.Wait()
		if activeListed(t, r, hex) {
			t.Fatal("torrent still listed 61s after the second viewer left")
		}
	})
}

// TestViewerChain_HTTP_UnknownPlaybackIdReleaseIsANoOp: a DELETE with a
// playback id that never acquired must not consume anyone's lease (and so
// must not drop the torrent), while the real owner's release still works.
func TestViewerChain_HTTP_UnknownPlaybackIdReleaseIsANoOp(t *testing.T) {
	tor := streamer.NewTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := streamer.NewForTesting()
		h := tor.InfoHash()
		streamer.RegisterChainFixture(s, h, tor)
		r := newViewerEngine(s)
		hex := h.HexString()

		openViewer(t, r, h, "id-1")
		closeViewer(t, r, h, "never-acquired")

		time.Sleep(chainWindow + time.Second)
		synctest.Wait()
		if !activeListed(t, r, hex) {
			t.Fatal("a release with a foreign playback id must not drop the torrent")
		}

		closeViewer(t, r, h, "id-1")
		time.Sleep(chainWindow + time.Second)
		synctest.Wait()
		if activeListed(t, r, hex) {
			t.Fatal("the real lease's release must drop the torrent")
		}
	})
}

// TestViewerChain_HTTP_OpenForInactiveHashIsASilentNoOp: a lease on a hash
// that is not active answers 200 but registers nothing — which is WHY the
// frontend must wait for the authoritative add before taking its lease.
func TestViewerChain_HTTP_OpenForInactiveHashIsASilentNoOp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := streamer.NewForTesting()
		r := newViewerEngine(s)
		ghost := metainfo.Hash{0x99} // never registered as active

		w := doReq(r, http.MethodPost, "/api/stream/"+ghost.HexString()+"/viewer?playback=id-9")
		if w.Code != http.StatusOK {
			t.Fatalf("POST viewer for inactive hash = %d %s", w.Code, w.Body)
		}
		if hashes := activeHashes(t, r); len(hashes) != 0 {
			t.Fatalf("inactive-hash lease must not list anything, got %v", hashes)
		}
	})
}
