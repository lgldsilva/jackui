package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// Regression: a favorite saved on the edge (ARM) kept that node's Jackett
// link (http://jackett:9117/dl/…); opened on the homelab it failed with
// "failed to fetch .torrent". The favorite must end up with a portable magnet
// (info_hash + the torrent's trackers) that any node can play.

const favTracker = "https://tracker.example/announce?passkey=PK"

func syncFavoriteSource(t *testing.T) {
	t.Helper()
	prev := runFavoriteSourceAsync
	runFavoriteSourceAsync = func(f func()) { f() }
	t.Cleanup(func() { runFavoriteSourceAsync = prev })
}

func attachFavorites(t *testing.T, s *streamer.Streamer) *streamer.FavoritesStore {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1, 2)
	favs, err := streamer.NewFavorites(pool)
	if err != nil {
		t.Fatalf("NewFavorites: %v", err)
	}
	s.SetFavorites(favs)
	return favs
}

func favoriteMagnet(t *testing.T, favs *streamer.FavoritesStore, userID int, name string) string {
	t.Helper()
	list, err := favs.List(context.Background(), userID, false, false)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, f := range list {
		if f.Name == name {
			return f.Magnet
		}
	}
	t.Fatalf("favorite %q not found", name)
	return ""
}

func favMetainfo(t *testing.T) *metainfo.MetaInfo {
	t.Helper()
	piece := metainfo.HashBytes([]byte("zzzz"))
	infoBytes, err := bencode.Marshal(metainfo.Info{Name: "Fav.mkv", PieceLength: 1 << 14, Pieces: piece[:], Length: 4})
	if err != nil {
		t.Fatalf("bencode.Marshal: %v", err)
	}
	return &metainfo.MetaInfo{InfoBytes: infoBytes, Announce: favTracker}
}

func favTorrentServer(t *testing.T, s *streamer.Streamer) (link string, h metainfo.Hash) {
	t.Helper()
	mi := favMetainfo(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _ = mi.Write(w) }))
	t.Cleanup(srv.Close)
	s.UpdateJackett(srv.URL, "KEY")
	return srv.URL + "/dl/indexer/?path=X", mi.HashInfoBytes()
}

func assertPortable(t *testing.T, got string, h metainfo.Hash, wantTracker bool) {
	t.Helper()
	m, err := metainfo.ParseMagnetUri(got)
	if err != nil || m.InfoHash != h {
		t.Fatalf("favorite source %q is not a magnet for %s (%v)", got, h.HexString(), err)
	}
	if wantTracker && (len(m.Trackers) != 1 || m.Trackers[0] != favTracker) {
		t.Errorf("trackers = %v, want the .torrent's announce list", m.Trackers)
	}
}

func postFavorite(t *testing.T, s *streamer.Streamer, userID int, body map[string]string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	raw, _ := json.Marshal(body)
	claims := &auth.Claims{UserID: userID, Username: "u", Role: auth.RoleUser}
	w := invokeCoverageHandlerWithClaims(t, StreamFavorite(s), http.MethodPost, "/api/stream/favorite", string(raw), nil, claims)
	if w.Code != http.StatusOK {
		t.Fatalf("favorite: status %d body %s", w.Code, w.Body.String())
	}
}

func TestStreamFavorite_IndexerLinkBecomesPortableMagnet(t *testing.T) {
	syncFavoriteSource(t)
	s := streamer.NewForTesting()
	favs := attachFavorites(t, s)
	link, h := favTorrentServer(t, s)

	postFavorite(t, s, 1, map[string]string{"name": "Fav", "infoHash": h.HexString(), "magnet": link})

	assertPortable(t, favoriteMagnet(t, favs, 1, "Fav"), h, true)
}

// An unreachable link (or no hash) keeps the favorite as saved: the play-time
// info_hash fallback still covers it.
func TestStreamFavorite_UnresolvableLinkIsKept(t *testing.T) {
	syncFavoriteSource(t)
	s := streamer.NewForTesting()
	favs := attachFavorites(t, s)
	dead := "http://" + closedLoopbackAddr(t) + "/dl/x"
	const h = "4731075e3b9da69d934513db47e767c940ac3872"

	postFavorite(t, s, 1, map[string]string{"name": "Dead", "infoHash": h, "magnet": dead})
	postFavorite(t, s, 1, map[string]string{"name": "NoHash", "magnet": dead})

	if got := favoriteMagnet(t, favs, 1, "Dead"); got != dead {
		t.Errorf("Dead: source %q, want the link kept", got)
	}
	if got := favoriteMagnet(t, favs, 1, "NoHash"); got != dead {
		t.Errorf("NoHash: source %q, want the link kept", got)
	}
}

// The favorite saved before this fix (link only) heals the first time it is
// played anywhere: here the link is dead and the info_hash fallback works.
func TestStreamAdd_HealsFavoriteHoldingADeadLink(t *testing.T) {
	s, dataDir := realStreamerEnv(t)
	defer s.Close()
	favs := attachFavorites(t, s)
	h := seedCachedMetainfo(t, dataDir)
	dead := "http://" + closedLoopbackAddr(t) + "/dl/indexer/?path=X"
	ctx := context.Background()
	if err := favs.Add(ctx, "Fav", h.HexString(), dead, "manual", 1); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := favs.Add(ctx, "Fav", h.HexString(), dead, "manual", 2); err != nil {
		t.Fatalf("Add: %v", err)
	}

	raw, _ := json.Marshal(map[string]string{"magnet": dead, "infoHash": h.HexString()})
	claims := &auth.Claims{UserID: 1, Username: "u", Role: auth.RoleUser}
	w := invokeCoverageHandlerWithClaims(t, StreamAdd(s, nil), http.MethodPost, "/api/stream/add", string(raw), nil, claims)
	if w.Code != http.StatusOK {
		t.Fatalf("stream add: status %d body %s", w.Code, w.Body.String())
	}

	assertPortable(t, favoriteMagnet(t, favs, 1, "Fav"), h, false)
	if got := favoriteMagnet(t, favs, 2, "Fav"); got != dead {
		t.Errorf("another user's favorite changed to %q", got)
	}
}

// Two accounts, one torrent, each with its own private tracker address: what the
// first one added is active when the second one saves and plays its own link.
func TestFavoriteNeverGetsAnotherAccountsTrackers(t *testing.T) {
	syncFavoriteSource(t)
	s, _ := realStreamerEnv(t)
	defer s.Close()
	favs := attachFavorites(t, s)
	link, h := favTorrentServer(t, s)
	const theirs = "https://tracker.example/announce?passkey=THEIRS"
	mi := favMetainfo(t)
	mi.Announce = theirs
	if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
		t.Fatalf("add: %v", err)
	}

	postFavorite(t, s, 2, map[string]string{"name": "Saved", "infoHash": h.HexString(), "magnet": link})
	assertPortable(t, favoriteMagnet(t, favs, 2, "Saved"), h, true)

	if err := favs.Add(t.Context(), "Played", h.HexString(), link, "manual", 1); err != nil {
		t.Fatalf("Add: %v", err)
	}
	raw, _ := json.Marshal(map[string]string{"magnet": link, "infoHash": h.HexString()})
	claims := &auth.Claims{UserID: 1, Username: "u", Role: auth.RoleUser}
	w := invokeCoverageHandlerWithClaims(t, StreamAdd(s, nil), http.MethodPost, "/api/stream/add", string(raw), nil, claims)
	if w.Code != http.StatusOK {
		t.Fatalf("stream add: status %d body %s", w.Code, w.Body.String())
	}
	assertPortable(t, favoriteMagnet(t, favs, 1, "Played"), h, true)
}

func TestPortableAfterAdd_MagnetSourceUntouched(t *testing.T) {
	const mag = "magnet:?xt=urn:btih:4731075e3b9da69d934513db47e767c940ac3872"
	if got := portableAfterAdd(context.Background(), streamer.NewForTesting(), mag, mag, "", 1); got != mag {
		t.Errorf("got %q, want the magnet unchanged", got)
	}
	// A failed resolve keeps the source the add used.
	dead := "http://" + closedLoopbackAddr(t) + "/dl/x"
	if got := portableAfterAdd(context.Background(), streamer.NewForTesting(), dead, dead, strings.Repeat("a", 40), 1); got != dead {
		t.Errorf("got %q, want the used source on failure", got)
	}
}
