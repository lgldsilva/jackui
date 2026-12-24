package streamer_test

// Regressions for UI POLL endpoints that must read WITHOUT touching
// lastAccess. Each case lives here because it only passes once its handler
// uses the monitoring path (GetUntouched) — viewer_chain_http_test.go must
// stay green on its own before those fixes. Harness helpers (newViewerEngine,
// doReq, openViewer, closeViewer, activeListed) come from
// viewer_chain_http_test.go.
//
//   - GET /api/stream/info/:hash          — the downloads Files tab (~5s poll)
//   - GET /api/stream/:h/:f/subtitles/auto — the player's auto-subtitle
//     status poll (1–2s while a search is pending)

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lgldsilva/jackui/internal/handlers"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// TestViewerChain_StreamInfoPollDoesNotPostponeTheDrop: GET /api/stream/info
// is a MONITORING poll — the downloads Files tab refreshes it every ~5s even
// after the player closed. A poll is not a read: it must neither postpone the
// post-viewer grace drop nor count as use, or merely LOOKING at the row would
// re-arm the window forever. Literal bounds for the default 60s window.
func TestViewerChain_StreamInfoPollDoesNotPostponeTheDrop(t *testing.T) {
	tor := streamer.NewTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := streamer.NewForTesting()
		h := tor.InfoHash()
		streamer.RegisterChainFixture(s, h, tor)
		r := newViewerEngine(s)
		r.GET("/api/stream/info/:hash", handlers.StreamInfo(s))
		hex := h.HexString()

		openViewer(t, r, h, "id-1")
		closeViewer(t, r, h, "id-1")

		// Every info poll during the window still answers 200 while the
		// torrent is active — but none of them may restart the window.
		for i := 0; i < 5; i++ {
			time.Sleep(10 * time.Second)
			synctest.Wait()
			if w := doReq(r, http.MethodGet, "/api/stream/info/"+hex); w.Code != http.StatusOK {
				t.Fatalf("info poll %d: status %d while the torrent should still be active", i+1, w.Code)
			}
		}

		// 61s after the release — past the default window, with the last poll
		// 11s behind: dropped with no manual call.
		time.Sleep(11 * time.Second)
		synctest.Wait()
		if activeListed(t, r, hex) {
			t.Fatal("info poll postponed the drop: torrent still listed 61s after the release")
		}
	})
}

// TestViewerChain_SubtitleAutoStatusPollDoesNotPostponeTheDrop: the player
// polls the auto-subtitle status every 1–2s while a search is pending, and one
// request already in flight can land right after the release. A poll is
// monitoring, not use — it must not re-arm the post-viewer grace window.
// Literal bounds for the default 60s window; a nil fetcher answers "none"
// right after the target validation, which is the line under test.
func TestViewerChain_SubtitleAutoStatusPollDoesNotPostponeTheDrop(t *testing.T) {
	tor := streamer.NewTestTorrent(t)
	synctest.Test(t, func(t *testing.T) {
		s := streamer.NewForTesting()
		h := tor.InfoHash()
		streamer.RegisterChainFixture(s, h, tor)
		r := newViewerEngine(s)
		r.GET("/api/stream/:hash/:file/subtitles/auto", handlers.SubtitlesAutoStatus(s, nil, nil, nil, nil, nil))
		hex := h.HexString()

		openViewer(t, r, h, "id-1")
		closeViewer(t, r, h, "id-1")

		// Every status poll during the window still answers 200 while the
		// torrent is active — but none of them may restart the window.
		for i := 0; i < 5; i++ {
			time.Sleep(10 * time.Second)
			synctest.Wait()
			if w := doReq(r, http.MethodGet, "/api/stream/"+hex+"/0/subtitles/auto"); w.Code != http.StatusOK {
				t.Fatalf("subtitle auto-status poll %d: status %d while the torrent should still be active", i+1, w.Code)
			}
		}

		// 61s after the release — past the default window, with the last poll
		// 11s behind: dropped with no manual call.
		time.Sleep(11 * time.Second)
		synctest.Wait()
		if activeListed(t, r, hex) {
			t.Fatal("subtitle auto-status poll postponed the drop: torrent still listed 61s after the release")
		}
	})
}
