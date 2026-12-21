package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// DownloadsPeers: the masked addr is for everyone; ip/port ONLY for an
// authenticated INTERACTIVE admin (AdminOnly's policy — role admin, amr !=
// device). Paired devices, regular users, anonymous requests and auth-disabled
// deployments (no claims at all) never see raw addresses.

func peersDownload(t *testing.T, store *downloads.Store, userID int) *downloads.Download {
	t.Helper()
	d, err := store.Create(context.Background(), downloads.Download{
		InfoHash:  "dddddddddddddddddddddddddddddddddddddddd",
		Magnet:    "magnet:?xt=urn:btih:dddddddddddddddddddddddddddddddddddddddd",
		Name:      "Peers fixture",
		FileIndex: downloads.FileIndexWholeTorrent,
		FileSize:  10,
		UserID:    userID,
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	return d
}

// stubPeers wires the streamer's test seam so the endpoint returns two peers
// sharing one masked prefix but with raw addresses, mimicking the real
// snapshot the streamer builds.
func stubPeers(t *testing.T, s *streamer.Streamer) {
	t.Helper()
	restore := s.SetPeerSnapshotsForTesting(func(metainfo.Hash) ([]streamer.PeerSnapshot, error) {
		return []streamer.PeerSnapshot{
			{
				Addr: "203.0.113.0/24", IP: "203.0.113.7", Port: 51469, ConnID: "conn-a",
				Network: "tcp", Client: "qBittorrent 4.6", Availability: 1, IsSeeder: true,
				DownRate: 10, Downloaded: 100,
			},
			{
				Addr: "203.0.113.0/24", IP: "203.0.113.99", Port: 51400, ConnID: "conn-b",
				Network: "utp", Availability: 0.5,
				UpRate: 20, Uploaded: 200,
			},
		}, nil
	})
	t.Cleanup(restore)
}

func getPeers(t *testing.T, claims *auth.Claims, store *downloads.Store, s *streamer.Streamer, id int) *httptest.ResponseRecorder {
	t.Helper()
	router := gin.New()
	router.Use(claimsMW(claims))
	router.GET("/downloads/:id/peers", DownloadsPeers(store, s))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/downloads/%d/peers", id), nil))
	return w
}

func decodePeersBody(t *testing.T, w *httptest.ResponseRecorder) ([]map[string]any, bool) {
	t.Helper()
	var resp struct {
		Peers  []map[string]any `json:"peers"`
		Active bool             `json:"active"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v (body %s)", err, w.Body.String())
	}
	if !resp.Active {
		t.Errorf("active = false, want true (seam returns peers)")
	}
	return resp.Peers, true
}

func TestDownloadsPeers_AdminInteractiveSeesIPPort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	d := peersDownload(t, store, 1)

	w := getPeers(t, &auth.Claims{UserID: 1, Username: "root", Role: auth.RoleAdmin}, store, s, d.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	peers, _ := decodePeersBody(t, w)
	if len(peers) != 2 {
		t.Fatalf("peers = %d, want 2", len(peers))
	}
	if peers[0]["ip"] != "203.0.113.7" || peers[0]["port"] != float64(51469) {
		t.Errorf("ip/port = %v/%v, want 203.0.113.7/51469 for interactive admin", peers[0]["ip"], peers[0]["port"])
	}
	// Masked addr stays present alongside the raw view.
	if peers[0]["addr"] != "203.0.113.0/24" {
		t.Errorf("addr = %v, want masked 203.0.113.0/24", peers[0]["addr"])
	}
	// The wire connId is owner-scoped: the INTERNAL id never serializes, and
	// the same connection yields different ids to different owners.
	if peers[0]["connId"] == "conn-a" || peers[0]["connId"] == "" {
		t.Errorf("connId = %v, want a derived owner-scoped id (not the internal %q)", peers[0]["connId"], "conn-a")
	}
	// Direction is NOT shipped: the UI derives it from downloaded/uploaded
	// deltas between polls. And the response must NEVER claim encryption —
	// anacrolix exposes only a preference, not negotiated encryption state.
	for _, key := range []string{"receiving", "sending", "encrypted"} {
		if _, has := peers[0][key]; has {
			t.Errorf("peer 0: %q key present on the wire, want omitted", key)
		}
	}
}

// The wire connId is derived from a process-private salt + the download OWNER
// id + the internal connection id: two owners looking at the SAME torrent (same
// hash, same swarm connections) must never see the same connection ids.
func TestDownloadsPeers_WireConnID_ScopedPerOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	d1 := peersDownload(t, store, 1)
	d2 := peersDownload(t, store, 2)

	w1 := getPeers(t, &auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleAdmin}, store, s, d1.ID)
	w2 := getPeers(t, &auth.Claims{UserID: 2, Username: "bob", Role: auth.RoleAdmin}, store, s, d2.ID)
	if w1.Code != http.StatusOK || w2.Code != http.StatusOK {
		t.Fatalf("status = %d/%d, want 200/200", w1.Code, w2.Code)
	}
	p1, _ := decodePeersBody(t, w1)
	p2, _ := decodePeersBody(t, w2)
	if p1[0]["connId"] == p2[0]["connId"] {
		t.Errorf("connId %v identical across owners on the same hash — not owner-scoped", p1[0]["connId"])
	}
	if p1[0]["connId"] == "conn-a" || p2[0]["connId"] == "conn-a" {
		t.Error("internal streamer connId leaked on the wire")
	}
}

// Same owner polling repeatedly must see stable ids per connection (row keys).
func TestDownloadsPeers_WireConnID_StablePerOwner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	d := peersDownload(t, store, 1)

	claims := &auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}
	w1 := getPeers(t, claims, store, s, d.ID)
	w2 := getPeers(t, claims, store, s, d.ID)
	p1, _ := decodePeersBody(t, w1)
	p2, _ := decodePeersBody(t, w2)
	if p1[0]["connId"] != p2[0]["connId"] || p1[1]["connId"] != p2[1]["connId"] {
		t.Errorf("connIds not stable across polls for the same owner: %v vs %v", p1, p2)
	}
	if p1[0]["connId"] == p1[1]["connId"] {
		t.Error("distinct connections collapsed onto one connId")
	}
}

func TestDownloadsPeers_AnonymousMaskedOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	// No claims = auth-disabled deployment: rows are owned by user 0. There is
	// no authenticated admin in that mode, so nobody may see raw addresses.
	d := peersDownload(t, store, 0)

	w := getPeers(t, nil, store, s, d.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	peers, _ := decodePeersBody(t, w)
	for i, p := range peers {
		if _, has := p["ip"]; has {
			t.Errorf("peer %d: ip key present for anonymous request, want omitted", i)
		}
		if _, has := p["port"]; has {
			t.Errorf("peer %d: port key present for anonymous request, want omitted", i)
		}
		if p["addr"] != "203.0.113.0/24" {
			t.Errorf("peer %d: addr = %v, want masked", i, p["addr"])
		}
	}
}

func TestDownloadsPeers_DeviceTokenMaskedOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	d := peersDownload(t, store, 1)

	// A paired-device token minted for an ADMIN account still never sees raw
	// addresses (same exclusion as AdminOnly).
	w := getPeers(t, &auth.Claims{UserID: 1, Username: "root", Role: auth.RoleAdmin, AMR: auth.AMRDevice}, store, s, d.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	peers, _ := decodePeersBody(t, w)
	for i, p := range peers {
		if _, has := p["ip"]; has {
			t.Errorf("peer %d: ip key present for paired device, want omitted", i)
		}
	}
}

func TestDownloadsPeers_RegularUserMaskedOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	d := peersDownload(t, store, 1)

	w := getPeers(t, &auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}, store, s, d.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	peers, _ := decodePeersBody(t, w)
	if len(peers) == 0 {
		t.Fatal("peers empty, want the masked rows")
	}
	if _, has := peers[0]["ip"]; has {
		t.Error("ip key present for regular user, want omitted")
	}
}

func TestDownloadsPeers_PrivateNoStore(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	// No claims (auth-disabled) → the row is owned by user 0, so the request
	// passes the scoped owner check and the cache policy is observable.
	d := peersDownload(t, store, 0)

	w := getPeers(t, nil, store, s, d.ID)
	if got := w.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q, want %q", got, "private, no-store")
	}
}

func TestDownloadsPeers_InvalidRawAddrOmittedForAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	restore := s.SetPeerSnapshotsForTesting(func(metainfo.Hash) ([]streamer.PeerSnapshot, error) {
		return []streamer.PeerSnapshot{{Addr: "", ConnID: "conn-x"}}, nil
	})
	t.Cleanup(restore)
	d := peersDownload(t, store, 1)

	w := getPeers(t, &auth.Claims{UserID: 1, Username: "root", Role: auth.RoleAdmin}, store, s, d.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body %s", w.Code, w.Body.String())
	}
	peers, _ := decodePeersBody(t, w)
	if _, has := peers[0]["ip"]; has {
		t.Error("ip key present for unvalidated address, want omitted")
	}
	// The wire connId is owner-scoped: derived, nonempty and stable for the
	// same owner — never the raw internal id.
	got, _ := peers[0]["connId"].(string)
	if got == "" || got == "conn-x" {
		t.Errorf("connId = %v, want a derived owner-scoped id (nonempty, not the raw conn-x)", peers[0]["connId"])
	}
	if w2 := getPeers(t, &auth.Claims{UserID: 1, Username: "root", Role: auth.RoleAdmin}, store, s, d.ID); w2.Code == http.StatusOK {
		p2, _ := decodePeersBody(t, w2)
		if p2[0]["connId"] != got {
			t.Errorf("connId not stable across polls for the same owner: %v vs %v", got, p2[0]["connId"])
		}
	}
}

// Scoped owner checks must survive the new fields: user 2 cannot read user 1's
// peers (404, same as before).
func TestDownloadsPeers_OwnerScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	s := streamer.NewForTesting()
	stubPeers(t, s)
	d := peersDownload(t, store, 1)

	w := getPeers(t, &auth.Claims{UserID: 2, Username: "mallory", Role: auth.RoleAdmin}, store, s, d.ID)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (scoped to owner)", w.Code)
	}
}
