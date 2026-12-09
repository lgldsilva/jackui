package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// A favorite saved on one node keeps that node's Jackett .torrent link
// (e.g. http://jackett:9117/dl/…, a name only the ARM's Docker network
// resolves). Played on another node the fetch fails; when the client also
// sends the info_hash, StreamAdd must retry with a bare-hash magnet (cache
// first, then DHT) instead of answering 502.

func seedCachedMetainfo(t *testing.T, dataDir string) metainfo.Hash {
	t.Helper()
	piece := metainfo.HashBytes([]byte("zzzz"))
	infoBytes, err := bencode.Marshal(metainfo.Info{
		Name: "Fav.mkv", PieceLength: 1 << 14, Pieces: piece[:], Length: 4,
	})
	if err != nil {
		t.Fatalf("bencode.Marshal: %v", err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: infoBytes}
	h := mi.HashInfoBytes()
	f, err := os.Create(filepath.Join(dataDir, ".metainfo", h.HexString()+".torrent"))
	if err != nil {
		t.Fatalf("create .torrent: %v", err)
	}
	defer func() { _ = f.Close() }()
	if err := mi.Write(f); err != nil {
		t.Fatalf("write .torrent: %v", err)
	}
	return h
}

func postStreamAddJSON(t *testing.T, h gin.HandlerFunc, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	raw, _ := json.Marshal(body)
	return invokeCoverageHandler(t, h, http.MethodPost, "/api/stream/add", string(raw))
}

func TestStreamAdd_DeadTorrentURLFallsBackToInfoHash(t *testing.T) {
	s, dataDir := realStreamerEnv(t)
	defer s.Close()
	h := seedCachedMetainfo(t, dataDir)
	dead := "http://" + closedLoopbackAddr(t) + "/dl/indexer/?path=X"

	w := postStreamAddJSON(t, StreamAdd(s, nil), map[string]string{
		"magnet": dead, "infoHash": strings.ToUpper(h.HexString()),
	})

	if w.Code != http.StatusOK {
		t.Fatalf("status %d body %s, want 200 via the info_hash fallback", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), h.HexString()) {
		t.Errorf("body %s should describe torrent %s", w.Body.String(), h.HexString())
	}
}

// Without a (valid) info_hash there is nothing to fall back to: the generic
// fetch failure stays, and a non-hex value is never spliced into a magnet.
func TestStreamAdd_NoFallbackWithoutValidInfoHash(t *testing.T) {
	for _, ih := range []string{"", "not-a-hash", strings.Repeat("a", 40) + "&tr=http://10.0.0.1/"} {
		w := postStreamAddJSON(t, StreamAdd(streamer.NewForTesting(), nil), map[string]string{
			"magnet": "http://" + closedLoopbackAddr(t) + "/dl/x", "infoHash": ih,
		})
		if w.Code != http.StatusBadGateway || w.Body.String() != genericStreamAddFetchFailure {
			t.Errorf("infoHash %q: status %d body %s, want 502 %s", ih, w.Code, w.Body.String(), genericStreamAddFetchFailure)
		}
	}
}

func TestStreamAddFallbackMagnet(t *testing.T) {
	const hex = "4731075e3b9da69d934513db47e767c940ac3872"
	cases := []struct {
		src, hash, want string
		ok              bool
	}{
		{"http://jackett:9117/dl/x", hex, "magnet:?xt=urn:btih:" + hex, true},
		{"HTTPS://t.example/x.torrent", strings.ToUpper(hex), "magnet:?xt=urn:btih:" + hex, true},
		{"magnet:?xt=urn:btih:" + hex, hex, "", false}, // already a magnet
		{"http://jackett:9117/dl/x", "", "", false},
		{"http://jackett:9117/dl/x", hex[:39], "", false},
		{"http://jackett:9117/dl/x", hex[:39] + "z", "", false},
	}
	for _, tc := range cases {
		got, ok := streamAddFallbackMagnet(tc.src, tc.hash)
		if got != tc.want || ok != tc.ok {
			t.Errorf("streamAddFallbackMagnet(%q, %q) = (%q, %v), want (%q, %v)", tc.src, tc.hash, got, ok, tc.want, tc.ok)
		}
	}
}

// The fallback ran but the swarm couldn't supply metadata either (unknown
// hash, no peers): the caller still gets the original generic 502.
func TestStreamAdd_FallbackFailureKeepsGenericFetchError(t *testing.T) {
	s, _ := realStreamerEnv(t)
	defer s.Close()

	w := postStreamAddJSON(t, StreamAdd(s, nil), map[string]string{
		"magnet":   "http://" + closedLoopbackAddr(t) + "/dl/x",
		"infoHash": "0123456789abcdef0123456789abcdef01234567",
	})

	if w.Code != http.StatusBadGateway || w.Body.String() != genericStreamAddFetchFailure {
		t.Fatalf("status %d body %s, want 502 %s", w.Code, w.Body.String(), genericStreamAddFetchFailure)
	}
}
