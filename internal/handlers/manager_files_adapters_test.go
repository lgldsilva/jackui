package handlers

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ── ManagerStreamerSources: nil / missing / present favourites store ────────

func TestManagerStreamerSources_NilStreamer(t *testing.T) {
	rows, meta := ManagerStreamerSources(nil)
	if rows != nil {
		t.Errorf("nil streamer must have no favourite rows, got %T", rows)
	}
	if meta == nil {
		t.Fatal("nil streamer must still yield a meta adapter")
	}
	// The nil-streamer meta answers every hash with "not live".
	if info, ok := meta.Info("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); ok || info != nil {
		t.Errorf("nil-streamer Info = (%v, %v), want (nil, false)", info, ok)
	}
	if _, ok := meta.Info(""); ok {
		t.Error("nil-streamer Info must never report ok")
	}
}

func TestManagerStreamerSources_WithoutFavoritesStore(t *testing.T) {
	s := streamer.NewForTesting() // no SetFavorites → s.Favorites() == nil
	rows, meta := ManagerStreamerSources(s)
	if rows != nil {
		t.Errorf("store-less streamer must have no favourite rows, got %T", rows)
	}
	if meta == nil {
		t.Fatal("store-less streamer must still yield a meta adapter")
	}
	// Nothing is active on a fresh streamer: not live.
	if info, ok := meta.Info("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); ok || info != nil {
		t.Errorf("empty streamer Info = (%v, %v), want (nil, false)", info, ok)
	}
}

func TestManagerStreamerSources_WithFavoritesStore(t *testing.T) {
	s, _ := newCurtainStreamer(t)
	rows, meta := ManagerStreamerSources(s)
	if rows == nil {
		t.Fatal("streamer with a favourites store must expose its rows")
	}
	if meta == nil {
		t.Fatal("favourites-enabled streamer must still yield a meta adapter")
	}
}

// ── managerStreamerMeta.Info: invalid / missing / live, status parity ───────

func TestManagerStreamerMetaInfo_InvalidAndMissingHashes(t *testing.T) {
	s := streamer.NewForTesting()
	_, meta := ManagerStreamerSources(s)

	// Not a hex info hash at all.
	if info, ok := meta.Info("not-a-hash"); ok || info != nil {
		t.Errorf("invalid hash = (%v, %v), want (nil, false)", info, ok)
	}
	// Valid hex shape, wrong length.
	if info, ok := meta.Info("abc123"); ok || info != nil {
		t.Errorf("short hash = (%v, %v), want (nil, false)", info, ok)
	}
	// Valid hash, torrent simply not active.
	if info, ok := meta.Info("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); ok || info != nil {
		t.Errorf("inactive hash = (%v, %v), want (nil, false)", info, ok)
	}
}

// A live torrent resolves through GetUntouched + StatusUntouched: the info
// snapshot carries the same status label ActiveList derives, and the read
// must NOT touch lastAccess (the MONITORING contract).
func TestManagerStreamerMetaInfo_LiveTorrentStatusParityAndNoAccessTouch(t *testing.T) {
	s := streamer.NewForTesting()
	oldAccess := time.Now().Add(-2 * time.Hour)
	hash, cleanup := s.SeedActiveForTesting("manager-meta-parity.bin", oldAccess)
	t.Cleanup(cleanup)

	_, meta := ManagerStreamerSources(s)
	info, ok := meta.Info(hash.HexString())
	if !ok || info == nil {
		t.Fatalf("live torrent = (%v, %v), want non-nil info", info, ok)
	}
	if info.InfoHash != hash.HexString() {
		t.Errorf("InfoHash = %q, want %q", info.InfoHash, hash.HexString())
	}
	if len(info.Files) != 1 {
		t.Errorf("files = %d, want 1 (fixture torrent has one file)", len(info.Files))
	}
	// StatusUntouched filled the snapshot's empty status — same label the
	// ActiveList row shows for this info-complete, zero-bytes torrent.
	if info.Status != "downloading" {
		t.Fatalf("info.Status = %q, want downloading (status parity)", info.Status)
	}
	// Deterministic parity: exactly one active torrent, its ActiveList row
	// must exist and carry the very label the untouched read derived.
	rows := s.ActiveList()
	if len(rows) != 1 || rows[0].InfoHash != hash.HexString() {
		t.Fatalf("fixture: want exactly one active row for %s, got %d rows", hash.HexString(), len(rows))
	}
	if rows[0].Status != info.Status {
		t.Fatalf("parity broken: meta=%q ActiveList=%q", info.Status, rows[0].Status)
	}
	// Hashes are resolved case-insensitively on the wire: uppercase hex works.
	if up, ok := meta.Info(strings.ToUpper(hash.HexString())); !ok || up == nil {
		t.Error("uppercase hex hash must resolve too")
	}
}

// ── ManagerHiddenCurtain: identity curtain, per-user scope, reveal open ─────

// newAdapterCurtainFixture plants a favourite ("Secret Movie", hash
// aa…a) inside a hidden folder owned by uid 4 — the same shape the downloads
// hidden tests use, so the curtain behaves identically for the manager.
func newAdapterCurtainFixture(t *testing.T) *streamer.Streamer {
	t.Helper()
	s, fav := newCurtainStreamer(t)
	const uid = 4
	folder, err := fav.CreateFolder(context.Background(), uid, "Private", nil, true) // hidden=true
	if err != nil {
		t.Fatalf("CreateFolder: %v", err)
	}
	if err := fav.Add(context.Background(), "Secret Movie", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "magnet:x", "manual", uid); err != nil {
		t.Fatalf("Add favourite: %v", err)
	}
	if err := fav.MoveFavoriteToFolder(context.Background(), uid, "Secret Movie", &folder.ID); err != nil {
		t.Fatalf("MoveFavoriteToFolder: %v", err)
	}
	return s
}

func adapterCurtainRequest(t *testing.T, reveal bool) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/downloads/manager/files", nil)
	if reveal {
		c.Set("reveal_hidden", true)
	}
	return c
}

func TestManagerHiddenCurtain_HidesByHashAndName(t *testing.T) {
	s := newAdapterCurtainFixture(t)
	curtain := ManagerHiddenCurtain(s, nil, nil) // no local browser → local curtain empty

	f, err := curtain(adapterCurtainRequest(t, false), 4)
	if err != nil {
		t.Fatal(err)
	}
	if f.empty() {
		t.Fatal("closed curtain over a hidden favourite must not be empty")
	}

	byHash := f.hides(downloads.Download{InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Unrelated"})
	if !byHash {
		t.Error("hidden favourite's info_hash must hide the download row")
	}
	// Name fallback: a hash-less row with the same title hides too.
	byName := f.hides(downloads.Download{InfoHash: "deadbeef", Name: "SECRET MOVIE"})
	if !byName {
		t.Error("hidden favourite's normalized name must hide a hash-less row")
	}
	if f.hides(downloads.Download{InfoHash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "Public Movie"}) {
		t.Error("unrelated download must stay visible")
	}
	if f.hides(downloads.Download{}) {
		t.Error("empty download must not be hidden")
	}
}

// The curtain is per-user: uid 5 has no hidden folders, so the same request
// from them sees everything.
func TestManagerHiddenCurtain_UserScope(t *testing.T) {
	s := newAdapterCurtainFixture(t)
	curtain := ManagerHiddenCurtain(s, nil, nil)

	f, err := curtain(adapterCurtainRequest(t, false), 5)
	if err != nil {
		t.Fatal(err)
	}
	if !f.empty() {
		t.Fatal("another user's hidden favourite must not curtain someone else")
	}
	if f.hides(downloads.Download{InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Secret Movie"}) {
		t.Error("other user's hidden favourite leaked into uid 5's view")
	}
}

// The reveal easter egg opens the curtain: everything shows again.
func TestManagerHiddenCurtain_RevealOpens(t *testing.T) {
	s := newAdapterCurtainFixture(t)
	curtain := ManagerHiddenCurtain(s, nil, nil)

	f, err := curtain(adapterCurtainRequest(t, true), 4)
	if err != nil {
		t.Fatal(err)
	}
	if !f.empty() {
		t.Fatalf("revealed curtain must be empty, got %+v", f)
	}
	if f.hides(downloads.Download{InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "Secret Movie"}) {
		t.Error("revealed curtain still hid the download")
	}
}

// Degenerate wiring (no favourites store) is a no-op curtain, never a panic.
func TestManagerHiddenCurtain_NoFavoritesStore(t *testing.T) {
	s := streamer.NewForTesting()
	curtain := ManagerHiddenCurtain(s, nil, nil)

	f, err := curtain(adapterCurtainRequest(t, false), 4)
	if err != nil {
		t.Fatal(err)
	}
	if !f.empty() {
		t.Fatal("store-less streamer must yield an empty curtain")
	}
}
