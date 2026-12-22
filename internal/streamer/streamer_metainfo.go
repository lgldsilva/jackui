package streamer

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

const (
	magnetPrefix           = "magnet:"
	errFileIndexOutOfRange = "file index %d out of range"
)

func (s *Streamer) metainfoPath(h metainfo.Hash) string {
	return filepath.Join(s.metainfoDir, h.HexString()+".torrent")
}

func (s *Streamer) MetainfoPath(h metainfo.Hash) string {
	return s.metainfoPath(h)
}

// ParseMagnet validates a magnet URI and extracts its info hash + display
// name without touching the network. Used by the import flow to preview what
// a pasted magnet resolves to before committing it to favorites.
func (s *Streamer) ParseMagnet(magnet string) (hash, name string, err error) {
	if i := strings.Index(magnet, magnetPrefix); i >= 0 {
		magnet = magnet[i:]
	}
	mi, err := metainfo.ParseMagnetUri(magnet)
	if err != nil {
		return "", "", fmt.Errorf("invalid magnet: %w", err)
	}
	name = mi.DisplayName
	if name == "" {
		name = mi.InfoHash.HexString()
	}
	return mi.InfoHash.HexString(), name, nil
}

// ImportTorrentBytes parses a raw .torrent file, persists its metainfo to the
// cache (so a later play skips the DHT round-trip), and returns the info hash
// + torrent name. Does NOT add the torrent to the active set — the import flow
// only records a favorite; playback adds it on demand.
func (s *Streamer) ImportTorrentBytes(data []byte) (hash, name string, err error) {
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return "", "", fmt.Errorf("invalid .torrent: %w", err)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return "", "", fmt.Errorf("unreadable .torrent metadata: %w", err)
	}
	h := mi.HashInfoBytes()
	// Persist so playback is instant (no DHT). Best-effort.
	if s.metainfoDir != "" {
		path := s.metainfoPath(h)
		if f, ferr := os.CreateTemp(s.metainfoDir, ".tmp-*.torrent"); ferr == nil {
			if werr := mi.Write(f); werr == nil {
				_ = f.Close()
				_ = os.Rename(f.Name(), path)
			} else {
				_ = f.Close()
				_ = os.Remove(f.Name())
			}
		}
	}
	name = info.Name
	if name == "" {
		name = h.HexString()
	}
	return h.HexString(), name, nil
}

// loadCachedMetainfo reads a persisted .torrent for the given hash.
// Returns nil if absent or unreadable — caller falls back to magnet flow.
func (s *Streamer) loadCachedMetainfo(h metainfo.Hash) *metainfo.MetaInfo {
	if s.metainfoDir == "" {
		return nil
	}
	mi, err := metainfo.LoadFromFile(s.metainfoPath(h))
	if err != nil {
		return nil
	}
	return mi
}

// persistMetainfo writes the torrent's metainfo to disk so the next cold
// open skips DHT. Best-effort — errors are logged but don't fail the Add.
func (s *Streamer) persistMetainfo(t *torrent.Torrent) {
	if s.metainfoDir == "" || t == nil {
		return
	}
	mi := t.Metainfo()
	s.restoreAuthorship(t.InfoHash(), &mi)
	path := s.metainfoPath(t.InfoHash())
	// Write to tmp + rename for atomicity (avoid leaving a half-written
	// file that loadCachedMetainfo would treat as garbage). Disk-full / perms
	// failures were silently swallowed — the .torrent cache never built and
	// future plays fell back to slow DHT with no log to explain why; surface it.
	short := t.InfoHash().HexString()[:8]
	f, err := os.CreateTemp(s.metainfoDir, ".tmp-*.torrent")
	if err != nil {
		log.Printf("streamer: persist metainfo (create temp) failed for %s: %v", short, err)
		return
	}
	if err := mi.Write(f); err != nil {
		_ = f.Close()
		_ = os.Remove(f.Name())
		log.Printf("streamer: persist metainfo (write) failed for %s: %v", short, err)
		return
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(f.Name())
		log.Printf("streamer: persist metainfo (close) failed for %s: %v", short, err)
		return
	}
	if err := os.Rename(f.Name(), path); err != nil {
		_ = os.Remove(f.Name())
		log.Printf("streamer: persist metainfo (rename) failed for %s: %v", short, err)
	}
}

// DropSeed stops seeding a torrent for good: it removes the PERSISTENT record
// (.seeds.db) so it does NOT come back on the next boot (resumeSeeding) and
// drops it from memory. Use for EXPLICIT user actions (stop seeding / remove
// torrent / delete download) — unlike the generic Drop (idle/health), which
// preserves the auto-seed. Without this, an auto-seeded torrent would
// reappear as "active" forever, even after being removed.
//
// Because this is an EXPLICIT user action, it bypasses the drop's
// activeReadGuard (the *arr stack's torrent-get renewed lastAccess every ~60s,
// keeping the guard permanently armed — every "Stop" was silently refused). It
// still refuses, though, when a viewer lease or a background download holds
// the torrent; in that case it returns the refusal error so the handler can
// answer 409 instead of faking success. ErrTorrentNotActive = idempotent
// (already gone). It also lifts a PinSeed, so the stop sticks.
func (s *Streamer) DropSeed(hash metainfo.Hash) error {
	s.UnpinSeed(hash)
	if s.seeds != nil {
		// Explicit user action: the persisted record must go even if the caller
		// disconnects (a dropped delete resurrects the seed on the next boot).
		dbc, cancel := dbCtx()
		defer cancel()
		if err := s.seeds.Remove(dbc, hash.HexString()); err != nil {
			log.Printf("streamer: remove persisted seed %s failed: %v", hash.HexString()[:8], err)
		}
	}
	return s.drop(hash, true)
}

// maybePersistSeed records a torrent that must keep seeding so it is resumed
// at boot: a pinned one, or a seed-tracker one that already holds verified
// data here. A seed-tracker torrent with no data yet (just opened to read its
// file list) is left to tickSeeds, which persists it once a piece completes.
func (s *Streamer) maybePersistSeed(t *torrent.Torrent) {
	if s.seeds == nil || t == nil {
		return
	}
	s.mu.Lock()
	_, pinned := s.pinnedSeeds[t.InfoHash()]
	match := !pinned && s.matchesSeedTrackerLocked(t)
	s.mu.Unlock()
	// seedData takes the client lock: read it outside s.mu.
	if keep := pinned || (match && seedData(t) == seedDataSome); !keep {
		return
	}
	if s.persistSeed(t) != nil {
		return
	}
	s.mu.Lock()
	if e, ok := s.active[t.InfoHash()]; ok && e.t == t {
		e.seedPersisted = true
	}
	s.mu.Unlock()
}

// persistSeed upserts t's seed record.
func (s *Streamer) persistSeed(t *torrent.Torrent) error {
	dbc, cancel := dbCtx()
	defer cancel()
	err := s.seeds.Add(dbc, t.InfoHash().HexString(), magnetFromTorrent(t), t.Name())
	if err != nil {
		log.Printf("streamer: persist seed %s failed: %v", t.InfoHash().HexString()[:8], err)
	}
	return err
}

// magnetFromTorrent reconstructs a magnet URI (info_hash + full announce list,
// passkeys included) good enough to re-add the torrent for seeding on boot.
func magnetFromTorrent(t *torrent.Torrent) string {
	mi := t.Metainfo()
	return magnetFromMetainfo(t.InfoHash(), t.Name(), &mi)
}
