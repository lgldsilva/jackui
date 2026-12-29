package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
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

// exportAs serves the cached torrent to a caller whose magnet has these
// trackers, and returns what they got.
func exportAs(t *testing.T, claims *auth.Claims, private bool, mi metainfo.MetaInfo, trackers ...string) *metainfo.MetaInfo {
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
	if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
		t.Fatal(err)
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
	magnet := "magnet:?xt=urn:btih:" + mi.HashInfoBytes().HexString()
	for _, tr := range trackers {
		magnet += "&tr=" + url.QueryEscape(tr)
	}
	c.Request = httptest.NewRequest("GET", "/x?magnet="+url.QueryEscape(magnet), nil)
	if claims != nil {
		c.Set("auth.claims", claims)
	}
	ConvertMagnetToTorrent(s)(c)
	got, err := metainfo.Load(bytes.NewReader(w.Body.Bytes()))
	if err != nil || w.Code != http.StatusOK || got.HashInfoBytes() != mi.HashInfoBytes() {
		t.Fatalf("%d, %v", w.Code, err)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	return got
}

func document(t *testing.T, mi *metainfo.MetaInfo) string {
	t.Helper()
	var b bytes.Buffer
	if err := mi.Write(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

const (
	publicTracker = "udp://tracker.opentrackr.org:1337/announce"
	callerTracker = "https://tracker.example/" + callerKey
)

// The metainfo cache is shared: a user who knows the hash must not get the
// passkey of whoever added the torrent, wherever a site puts it.
func TestConvertMagnetToTorrent_HidesAnotherUsersPasskey(t *testing.T) {
	user := &auth.Claims{UserID: 2, Role: auth.RoleUser}
	paired := &auth.Claims{UserID: 1, Role: auth.RoleAdmin, AMR: auth.AMRDevice}
	list := [][]string{{publicTracker}}
	for name, tc := range map[string]struct {
		private bool
		mi      metainfo.MetaInfo
	}{
		"private":                 {true, metainfo.MetaInfo{Announce: "https://t.example/announce/" + ownerKey}},
		"private, plain URL":      {true, metainfo.MetaInfo{Announce: "https://secret.example/announce"}},
		"known site":              {false, metainfo.MetaInfo{Announce: "https://amigos-share.club/announce/" + ownerKey}},
		"announce beside a list":  {false, metainfo.MetaInfo{Announce: "https://t.example/announce?passkey=" + ownerKey, AnnounceList: list}},
		"key before the announce": {false, metainfo.MetaInfo{AnnounceList: [][]string{{"https://t.example/" + ownerKey + "/announce"}}}},
		"key in the host":         {false, metainfo.MetaInfo{Announce: "https://" + ownerKey + ".t.example/announce"}},
		"short key in the host":   {false, metainfo.MetaInfo{Announce: "https://" + ownerKey[:16] + ".t.example/announce"}},
		"key in the texts":        {false, metainfo.MetaInfo{Announce: publicTracker, Comment: ownerKey, CreatedBy: ownerKey, Encoding: ownerKey}},
		"key as the user":         {false, metainfo.MetaInfo{Announce: "https://" + ownerKey + "@t.example/announce"}},
		"key in a web seed":       {false, metainfo.MetaInfo{Announce: publicTracker, UrlList: []string{"https://seed.example/" + ownerKey}}},
	} {
		for _, claims := range []*auth.Claims{user, paired} {
			got := exportAs(t, claims, tc.private, tc.mi, callerTracker)
			if doc := document(t, got); strings.Contains(doc, ownerKey[:16]) || strings.Contains(doc, "secret.example") {
				t.Errorf("%s: %s got the owner's URL", name, claims.Role)
			}
			if got.Announce != callerTracker {
				t.Errorf("%s: announce = %q, want the caller's own", name, got.Announce)
			}
		}
	}
}

// Whoever knows only the hash gets the public trackers of a public torrent.
func TestConvertMagnetToTorrent_ByHashAlone(t *testing.T) {
	user := &auth.Claims{UserID: 2, Role: auth.RoleUser}
	for _, private := range []bool{true, false} {
		got := exportAs(t, user, private, metainfo.MetaInfo{
			AnnounceList: [][]string{{"https://t.example/" + ownerKey}, {publicTracker}},
			UrlList:      []string{"https://seed.example/" + ownerKey},
			PieceLayers:  map[string]string{ownerKey: ownerKey},
		})
		want := publicTracker
		if private {
			want = ""
		}
		if got.Announce != want || len(got.UrlList) != 0 || strings.Contains(document(t, got), ownerKey) {
			t.Errorf("private=%v: announce = %q, want %q", private, got.Announce, want)
		}
	}
}

func TestConvertMagnetToTorrent_KeepsTheTrackersTheCallerMaySee(t *testing.T) {
	private := metainfo.MetaInfo{Announce: "https://t.example/announce/" + ownerKey}
	for name, claims := range map[string]*auth.Claims{"admin": {UserID: 1, Role: auth.RoleAdmin}, "no auth": nil} {
		if got := exportAs(t, claims, true, private); got.Announce != private.Announce {
			t.Errorf("%s: announce = %q", name, got.Announce)
		}
	}
	got := exportAs(t, &auth.Claims{UserID: 2, Role: auth.RoleUser}, false, metainfo.MetaInfo{Announce: publicTracker, AnnounceList: [][]string{{publicTracker}, {"not a url%"}}}, callerTracker)
	if want := [][]string{{callerTracker}, {publicTracker}}; !reflect.DeepEqual([][]string(got.AnnounceList), want) {
		t.Errorf("public torrent: trackers = %q, want %q", got.AnnounceList, want)
	}
}
