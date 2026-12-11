package handlers

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// validTorrentOfSize builds a well-formed single-file v1 .torrent of EXACTLY
// size bytes: the pieces string carries the bulk (a real big torrent is big
// for the same reason — one 20-byte SHA-1 per piece) and a top-level comment
// pads the remainder ("comment" sorts before "info", keeping the dict canonical).
func validTorrentOfSize(t *testing.T, size int) []byte {
	t.Helper()
	const pieceLen = 16 << 10
	n := (size - 512) / 20
	var info bytes.Buffer
	info.WriteString("d6:lengthi" + strconv.Itoa(n*pieceLen) + "e4:name7:big.mkv12:piece lengthi" + strconv.Itoa(pieceLen) + "e6:pieces")
	info.WriteString(strconv.Itoa(n*20) + ":")
	info.Write(bytes.Repeat([]byte{0xAB}, n*20))
	info.WriteString("e")
	remaining := size - len("d4:info") - info.Len() - len("e") - len("7:comment")
	k := remaining - 2
	for k+len(strconv.Itoa(k))+1 != remaining {
		k--
	}
	var doc bytes.Buffer
	doc.Grow(size)
	doc.WriteString("d7:comment" + strconv.Itoa(k) + ":" + strings.Repeat("p", k) + "4:info")
	doc.Write(info.Bytes())
	doc.WriteString("e")
	if doc.Len() != size {
		t.Fatalf("built torrent is %d bytes, want %d", doc.Len(), size)
	}
	return doc.Bytes()
}

// Regression (11/12 toast "torrent file too large"): a VALID .torrent above
// the old 16 MiB cap must get past the size gate and the metainfo parse.
// NewForTesting has no anacrolix client, so a request that got that far ends
// in AddMetainfo's "torrent client unavailable" — proof the file was accepted.
func TestStreamAddTorrentFile_ValidTorrentAbove16MiBAccepted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/add-file", StreamAddTorrentFile(streamer.NewForTesting()))

	w := addFileMultipart(t, r, validTorrentOfSize(t, 17<<20))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "torrent client unavailable") {
		t.Fatalf("17 MiB valid torrent: status %d body %s; want it parsed and handed to AddMetainfo", w.Code, w.Body.String())
	}
}

// A file of EXACTLY the cap is accepted even though the multipart envelope
// (boundary, part headers) pushes the request body past it.
func TestStreamAddTorrentFile_ValidTorrentAtCapAccepted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/add-file", StreamAddTorrentFile(streamer.NewForTesting()))

	w := addFileMultipart(t, r, validTorrentOfSize(t, streamAddFileCap))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "torrent client unavailable") {
		t.Fatalf("torrent at the cap: status %d body %s; want it parsed and handed to AddMetainfo", w.Code, w.Body.String())
	}
}

// With the large-parse gate full, a large upload waits only as long as its
// request lives and then answers 503 instead of piling another ~3x-in-memory
// parse on top.
func TestStreamAddTorrentFile_LargeParseGateBusy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/stream/add-file", StreamAddTorrentFile(streamer.NewForTesting()))

	for range 2 {
		release, err := torrentcap.AcquireLarge(context.Background(), torrentcap.LargeThreshold+1)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "big.torrent")
	_, _ = fw.Write(validTorrentOfSize(t, int(torrentcap.LargeThreshold)+1))
	_ = mw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/api/stream/add-file", &buf).WithContext(ctx)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d body %s, want 503", w.Code, w.Body.String())
	}
}
