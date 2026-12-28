package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const (
	ownerKey  = "0123456789abcdef0123456789abcdef"
	callerKey = "fedcba9876543210fedcba9876543210"
)

// exportAs serves the cached torrent to a caller whose magnet carries their own
// tracker, and returns what they got.
func exportAs(t *testing.T, claims *auth.Claims, private bool, announce string) *metainfo.MetaInfo {
	t.Helper()
	gin.SetMode(gin.TestMode)
	s, err := streamer.NewOfflineForTesting(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info := metainfo.Info{Name: "pack", PieceLength: 16384, Length: 1, Pieces: make([]byte, 20)}
	if private {
		info.Private = new(true)
	}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw, Announce: announce, AnnounceList: [][]string{{announce}}, UrlList: []string{"https://seed.example/" + ownerKey}}
	if !private && !strings.Contains(announce, ownerKey) {
		mi.UrlList = nil
	}
	var doc bytes.Buffer
	if err := mi.Write(&doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.MetainfoPath(mi.HashInfoBytes()), doc.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	magnet := "magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString() + "&tr=" + url.QueryEscape("https://tracker.example/"+callerKey)
	c.Request = httptest.NewRequest("GET", "/x?magnet="+url.QueryEscape(magnet), nil)
	if claims != nil {
		c.Set("auth.claims", claims)
	}
	ConvertMagnetToTorrent(s)(c)
	body := w.Body.Bytes()
	got, err := metainfo.Load(bytes.NewReader(body))
	if err != nil || w.Code != http.StatusOK || got.HashInfoBytes() != mi.HashInfoBytes() {
		t.Fatalf("%d, %v", w.Code, err)
	}
	return got
}

func leaksOwner(mi *metainfo.MetaInfo) bool {
	var b bytes.Buffer
	_ = mi.Write(&b)
	return bytes.Contains(b.Bytes(), []byte(ownerKey))
}

// The metainfo cache is shared: a user who knows the hash must not get the
// passkey of whoever added the torrent.
func TestConvertMagnetToTorrent_HidesAnotherUsersPasskey(t *testing.T) {
	user := &auth.Claims{UserID: 2, Role: auth.RoleUser}
	paired := &auth.Claims{UserID: 1, Role: auth.RoleAdmin, AMR: auth.AMRDevice}
	for name, tc := range map[string]struct {
		private  bool
		announce string
	}{
		"private":            {true, "https://tracker.example/announce/" + ownerKey},
		"known site, public": {false, "https://amigos-share.club/announce/" + ownerKey},
		"key in the URL":     {false, "https://other.example/announce?passkey=" + ownerKey},
	} {
		for _, claims := range []*auth.Claims{user, paired} {
			got := exportAs(t, claims, tc.private, tc.announce)
			if leaksOwner(got) {
				t.Errorf("%s: %s got the owner's key", name, claims.Role)
			}
			if got.Announce != "https://tracker.example/"+callerKey || len(got.AnnounceList) != 1 {
				t.Errorf("%s: trackers = %q %q, want the caller's own", name, got.Announce, got.AnnounceList)
			}
		}
	}
}

func TestConvertMagnetToTorrent_KeepsTheCachedTrackers(t *testing.T) {
	private := "https://tracker.example/announce/" + ownerKey
	admin := &auth.Claims{UserID: 1, Role: auth.RoleAdmin}
	for name, claims := range map[string]*auth.Claims{"admin": admin, "no auth": nil} {
		if got := exportAs(t, claims, true, private); got.Announce != private {
			t.Errorf("%s: announce = %q", name, got.Announce)
		}
	}
	public := "udp://tracker.example:1337/announce"
	if got := exportAs(t, &auth.Claims{UserID: 2, Role: auth.RoleUser}, false, public); got.Announce != public {
		t.Errorf("public torrent: announce = %q", got.Announce)
	}
}
