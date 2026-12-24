// export_test.go re-exports package-internal fixtures for the external test
// package (streamer_test, same directory): internal/handlers imports streamer,
// so an internal test file here cannot import the handlers (import cycle) —
// the external file plus these exports breaks the knot.
package streamer

import (
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

// NewTestTorrent exposes newTestTorrent: a minimal info-complete torrent in a
// throwaway no-network client (NoDHT, no trackers, no TCP/uTP).
var NewTestTorrent = newTestTorrent

// RegisterChainFixture installs tor in s.active under h with NO viewer — the
// state a player finds right after its add resolved. h must be tor.InfoHash():
// the listing (buildInfo) reports the torrent's OWN hash, and the lease chain
// keys everything by it. Only t needs to be set: every other entry field's
// zero value is exactly what ActiveList (buildInfo / statusForLocked), the
// lease acquire/release paths and the grace-drop read on a bare
// NewForTesting streamer.
func RegisterChainFixture(s *Streamer, h metainfo.Hash, tor *torrent.Torrent) {
	s.mu.Lock()
	s.active[h] = &entry{t: tor}
	s.mu.Unlock()
}
