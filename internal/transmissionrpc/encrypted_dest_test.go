package transmissionrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// encMounts: /m/media is plaintext with an encrypted mount nested at
// /m/media/vault (deepest match decides); /m/secret is encrypted.
func encMounts() []config.ExternalMount {
	return []config.ExternalMount{
		{Name: "media", Path: "/m/media"},
		{Name: "vault", Path: "/m/media/vault", Encrypt: true},
		{Name: "secret", Path: "/m/secret", Encrypt: true},
	}
}

func encHandler(t *testing.T, st *downloads.Store, downloadDir, sharedDir string, promote bool) *Handler {
	t.Helper()
	h := NewHandler(st, nil, nil, "/data", downloadDir, sharedDir, func() bool { return promote })
	h.SetMounts(encMounts)
	return h
}

// postRPC drives the real Gin route (auth disabled → system identity).
func postRPC(t *testing.T, h *Handler, method string, args map[string]interface{}) rpcResponse {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h.RegisterRoutes(router)
	body, err := json.Marshal(rpcRequest{Method: method, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/transmission/rpc", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: HTTP %d: %s", method, w.Code, w.Body.String())
	}
	var resp rpcResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func magnetArgs(dir string) map[string]interface{} {
	return map[string]interface{}{
		"filename":     magnetPrefix + strings.Repeat("c", 40),
		"download-dir": dir,
	}
}

func TestOnEncryptedMount_Matching(t *testing.T) {
	h := encHandler(t, nil, "/dl", "", false)
	cases := map[string]bool{
		"":                      false,
		"/m/media":              false,
		"/m/media/tv":           false,
		"/m/media/vault":        true,
		"/m/media/vault/tv/x":   true,
		"/m/media/vaultish":     false, // component-aware, not a string prefix
		"/m/secret":             true,
		"/m/secret2/x":          false,
		"/m/secret/../media/tv": false, // cleaned before matching
		"/elsewhere":            false,
	}
	for p, want := range cases {
		if got := h.onEncryptedMount(p); got != want {
			t.Errorf("onEncryptedMount(%q) = %v, want %v", p, got, want)
		}
	}
	if NewHandler(nil, nil, nil, "", "", "", nil).onEncryptedMount("/m/secret") {
		t.Error("no mounts wired must mean plaintext")
	}
}

func TestTorrentAdd_RefusesEncryptedDownloadDir(t *testing.T) {
	h := encHandler(t, nil, "/dl", "", false)
	for _, dir := range []string{"/m/secret/tv", "/m/media/vault/movies"} {
		resp := postRPC(t, h, "torrent-add", magnetArgs(dir))
		if resp.Result != errEncryptedDownloadDir {
			t.Errorf("download-dir %q: result = %q, want refusal", dir, resp.Result)
		}
	}
}

func TestTorrentAdd_RefusesEncryptedDefaultDir(t *testing.T) {
	h := encHandler(t, nil, "/m/secret/downloads", "", false)
	if resp := postRPC(t, h, "torrent-add", magnetArgs("")); resp.Result != errEncryptedDownloadDir {
		t.Errorf("result = %q, want refusal (server download dir is encrypted)", resp.Result)
	}
}

func TestTorrentAdd_RefusesEncryptedPromoteTarget(t *testing.T) {
	// Shared tree is plaintext but its "vault" category folder is an encrypted mount.
	h := encHandler(t, nil, "/m/secret/ignored", "/m/media", true)
	args := magnetArgs("/arr/downloads")
	args["labels"] = []interface{}{"vault"}
	if resp := postRPC(t, h, "torrent-add", args); resp.Result != errEncryptedPromoteDir {
		t.Errorf("result = %q, want auto-promote refusal", resp.Result)
	}
}

func TestRefuseEncryptedAdd_PlaintextPaths(t *testing.T) {
	// Auto-promote on: a plaintext category passes even though downloadDir is
	// encrypted (finished *arr downloads land in sharedDir/<category>).
	h := encHandler(t, nil, "/m/secret/dl", "/m/media", true)
	if msg := h.refuseEncryptedAdd(torrentAddArgs{downloadDir: "/arr/dl", labels: []string{"tv"}}); msg != "" {
		t.Errorf("plaintext promote target refused: %q", msg)
	}
	// Near-miss sibling of an encrypted mount stays plaintext.
	h = encHandler(t, nil, "/m/media/vaultish", "", false)
	if msg := h.refuseEncryptedAdd(torrentAddArgs{downloadDir: "/m/media/vaultish/tv"}); msg != "" {
		t.Errorf("sibling path refused: %q", msg)
	}
}

func TestTorrentAdd_PlaintextAccepted(t *testing.T) {
	st := newTestStore(t)
	h := encHandler(t, st, "/m/media/dl", "", false)
	resp := postRPC(t, h, "torrent-add", magnetArgs("/m/media/tv"))
	if resp.Result != "success" {
		t.Fatalf("plaintext add refused: %q", resp.Result)
	}
	all, err := st.ListAll(context.Background())
	if err != nil || len(all) != 1 || all[0].Source != downloads.SourceArr {
		t.Fatalf("rows = %+v (err %v), want one *arr row", all, err)
	}
}

func TestTorrentSetLocation_RefusesEncrypted(t *testing.T) {
	h := encHandler(t, nil, "/m", "", false)
	args := map[string]interface{}{"ids": []interface{}{float64(1)}, "location": "/m/media/vault/tv", "move": true}
	if resp := postRPC(t, h, "torrent-set-location", args); resp.Result != errEncryptedLocation {
		t.Errorf("result = %q, want location refusal", resp.Result)
	}
	// Plaintext location inside the allowed tree still succeeds (nil store: no rows).
	args["location"] = "/m/media/tv"
	if resp := postRPC(t, h, "torrent-set-location", args); resp.Result != "success" {
		t.Errorf("plaintext location: result = %q", resp.Result)
	}
}

func TestTorrentSetLocation_PlaintextMovesRow(t *testing.T) {
	st := newTestStore(t)
	hash := strings.Repeat("d", 40)
	d, err := st.Create(context.Background(), downloads.Download{
		UserID: 1, InfoHash: hash, FileIndex: downloads.FileIndexWholeTorrent, Magnet: magnetPrefix + hash,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := encHandler(t, st, "/m", "", false)
	enc := map[string]interface{}{"ids": []interface{}{float64(d.ID)}, "location": "/m/secret/x"}
	if resp := postRPC(t, h, "torrent-set-location", enc); resp.Result != errEncryptedLocation {
		t.Fatalf("result = %q, want refusal", resp.Result)
	}
	got, err := st.Get(context.Background(), 1, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(got.FilePath, "/m/secret") {
		t.Errorf("refused set-location still changed file_path to %q", got.FilePath)
	}
	plain := map[string]interface{}{"ids": []interface{}{float64(d.ID)}, "location": "/m/media/x"}
	if resp := postRPC(t, h, "torrent-set-location", plain); resp.Result != "success" {
		t.Fatalf("plaintext set-location: %q", resp.Result)
	}
	if got, _ = st.Get(context.Background(), 1, d.ID); got.FilePath != filepath.Clean("/m/media/x") {
		t.Errorf("file_path = %q, want /m/media/x", got.FilePath)
	}
}

func TestSessionSet_RefusesEncryptedDownloadDir(t *testing.T) {
	h := encHandler(t, nil, "/dl", "", false)
	resp := postRPC(t, h, "session-set", map[string]interface{}{"download-dir": "/m/secret/tv", keyStartAdded: false})
	if resp.Result != errEncryptedDownloadDir {
		t.Fatalf("result = %q, want refusal", resp.Result)
	}
	if !h.startAddedTorrents {
		t.Error("a refused session-set must not apply its other fields")
	}
	if resp := postRPC(t, h, "session-set", map[string]interface{}{"download-dir": "/m/media/tv"}); resp.Result != "success" {
		t.Errorf("plaintext download-dir: result = %q", resp.Result)
	}
}

func TestTorrentSet_RefusesLabelIntoEncryptedPromote(t *testing.T) {
	h := encHandler(t, nil, "/dl", "/m/media", true)
	args := map[string]interface{}{"ids": []interface{}{float64(1)}, "labels": []interface{}{"vault"}}
	if resp := postRPC(t, h, "torrent-set", args); resp.Result != errEncryptedPromoteDir {
		t.Errorf("result = %q, want auto-promote refusal", resp.Result)
	}
	for _, raw := range []interface{}{nil, []interface{}{}, []interface{}{42.0}, []interface{}{"tv"}} {
		if msg := h.refuseEncryptedLabels(raw); msg != "" {
			t.Errorf("labels %v refused: %q", raw, msg)
		}
	}
	// Auto-promote off: labels never steer the destination.
	off := encHandler(t, nil, "/dl", "/m/media", false)
	if msg := off.refuseEncryptedLabels([]interface{}{"vault"}); msg != "" {
		t.Errorf("auto-promote off refused label: %q", msg)
	}
}

// JSON-RPC 2.0 (Transmission 4.1+) carries the refusal in error.message.
func TestJSONRPC_RefusalIsAnError(t *testing.T) {
	h := encHandler(t, nil, "/dl", "", false)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	h.RegisterRoutes(router)
	body := `{"jsonrpc":"2.0","method":"torrent_add","id":1,"params":{"filename":"` +
		magnetPrefix + strings.Repeat("e", 40) + `","download_dir":"/m/secret/tv"}}`
	req := httptest.NewRequest(http.MethodPost, "/transmission/rpc", strings.NewReader(body))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var resp jsonRPCResp
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Error == nil || resp.Error.Message != errEncryptedDownloadDir {
		t.Errorf("JSON-RPC response = %s, want error %q", w.Body.String(), errEncryptedDownloadDir)
	}
}
