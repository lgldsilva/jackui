package handlers

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/config"
)

// Regression: saving the stream settings on an edge put the seed-tracker list in
// force there, although boot leaves it out so the primary's passkey is not
// announced from a second IP.
func TestSeedTrackers_GoLiveOnlyOnThePrimary(t *testing.T) {
	info, err := bencode.Marshal(metainfo.Info{Name: "a", Length: 1, PieceLength: 1 << 14, Pieces: make([]byte, 20)})
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: info, Announce: "http://private.example/announce"}
	s, dir := realStreamerEnv(t)
	defer s.Close()
	hash := mi.HashInfoBytes()
	f, err := os.Create(filepath.Join(dir, ".metainfo", hash.HexString()+".torrent"))
	if err != nil {
		t.Fatal(err)
	}
	if err := mi.Write(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	const body = `{"seedTrackers":["private.example"]}`
	edge, path := newTestConfig(t)
	edge.Node.Role = config.NodeRoleEdge
	if w := sendJSON(StreamUpdateSettings(edge, path, s), http.MethodPut, body); w.Code != http.StatusOK || s.MatchesSeedTrackerCached(hash) {
		t.Errorf("edge: status = %d, seeding = %v", w.Code, s.MatchesSeedTrackerCached(hash))
	}
	primary, path := newTestConfig(t)
	if w := sendJSON(NewPreferences(primary, path, s).Patch, http.MethodPatch, body); w.Code != http.StatusOK || !s.MatchesSeedTrackerCached(hash) {
		t.Errorf("primary: status = %d, seeding = %v", w.Code, s.MatchesSeedTrackerCached(hash))
	}
}
