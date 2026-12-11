package transmissionrpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/torrentcap"
)

// bigTorrent builds a well-formed single-file .torrent of about size bytes;
// the pieces string carries the bulk, as in a real large torrent.
func bigTorrent(size int) []byte {
	const pieceLen = 16 << 10
	n := (size - 256) / 20
	var b bytes.Buffer
	b.WriteString("d4:infod6:lengthi" + strconv.Itoa(n*pieceLen) + "e4:name7:big.mkv12:piece lengthi" + strconv.Itoa(pieceLen) + "e6:pieces" + strconv.Itoa(n*20) + ":")
	b.Write(bytes.Repeat([]byte{0xCD}, n*20))
	b.WriteString("ee")
	return b.Bytes()
}

// The RPC body carries the .torrent as base64: it must fit the shared
// .torrent cap once encoded, plus the JSON envelope.
func TestMaxRPCBodyFitsEncodedTorrentCap(t *testing.T) {
	if maxRPCBodyBytes < int64(base64.StdEncoding.EncodedLen(int(torrentcap.MaxBytes)))+(64<<10) {
		t.Fatalf("maxRPCBodyBytes = %d cannot carry a base64 %d-byte .torrent", maxRPCBodyBytes, torrentcap.MaxBytes)
	}
}

func TestAddTorrentMetainfo_AboveCap(t *testing.T) {
	h := NewHandler(nil, nil, nil, "/data", "/data", "", nil)
	b64 := base64.StdEncoding.EncodeToString(make([]byte, torrentcap.MaxBytes+1))
	if _, _, _, err := h.addTorrentMetainfo(b64); !errors.Is(err, torrentcap.ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// Regression: a 17 MiB .torrent sent as torrent-add metainfo (~23 MiB of
// base64) used to be cut by the 16 MiB RPC body cap and answered "invalid
// request"; it must now be parsed and queued.
func TestRPC_TorrentAddLargeMetainfo(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	h := NewHandler(newTestStore(t), nil, nil, "/data", "/data", "", nil)
	router := gin.New()
	h.RegisterRoutes(router)

	b64 := base64.StdEncoding.EncodeToString(bigTorrent(17 << 20))
	body := `{"method":"torrent-add","arguments":{"metainfo":"` + b64 + `"}}`
	w := rpcPost(t, router, "", body)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"result":"success"`) {
		t.Fatalf("status %d body %.300s, want success", w.Code, w.Body.String())
	}
}

func TestTorrentHashFrom(t *testing.T) {
	h, err := torrentHashFrom(context.Background(), bytes.NewReader(bigTorrent(4096)))
	if err != nil || len(h) != 40 || strings.ToLower(h) != h {
		t.Fatalf("hash %q err %v", h, err)
	}
	over := io.MultiReader(bytes.NewReader(bigTorrent(4096)), io.LimitReader(zeroReader{}, torrentcap.MaxBytes))
	if _, err := torrentHashFrom(context.Background(), over); !errors.Is(err, torrentcap.ErrTooLarge) {
		t.Fatalf("oversize: err %v, want ErrTooLarge", err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}
