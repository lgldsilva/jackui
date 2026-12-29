package streamer

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"golang.org/x/text/unicode/norm"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// CacheHolds answers, from the shared database, which torrents the cache TTL
// must leave alone. It reads the tables directly, so a node without a download
// queue (the edge) applies the same rules as the primary.
type CacheHolds struct{ db *dbutil.DB }

// NewCacheHolds wires the store onto the shared Postgres pool.
func NewCacheHolds(pool *sql.DB) *CacheHolds {
	if pool == nil {
		return nil
	}
	return &CacheHolds{db: dbutil.Wrap(pool)}
}

// Everything but favourites: any download row whatever its status, seeds (one
// whose boot resume failed is in no in-memory set), seed goals, publications
// still reading this disk, and what the library saw played since the cutoff.
const sqlHeldTorrents = `
	SELECT lower(COALESCE(info_hash, '')), COALESCE(name, '') FROM downloads
	UNION SELECT lower(info_hash), COALESCE(name, '') FROM seeds
	UNION SELECT lower(info_hash), '' FROM seed_goals
	UNION SELECT split_part(lower(source_path), '/', 2), '' FROM publication_intents
		WHERE state NOT IN ('remote_verified', 'failed') AND starts_with(lower(source_path), 'torrent/')
	UNION SELECT lower(info_hash), '' FROM library WHERE last_played_at > ?`

// heldTorrents is one reading of the holds.
type heldTorrents struct {
	hashes, names map[string]bool
	paths         []string // files and folders the database names
	onDrive       []string // the files it names in one of those folders
	favNames      map[string]bool
	// nameless are the favourites no hash identifies, by normalized name.
	nameless []string
}

// sqlHeldPaths are the files and folders others keep: a finished download may be
// under an entry of any name, both ends of the moves not finished yet, and
// where a Drive destination is mounted.
const sqlHeldPaths = `
	SELECT path, kind FROM (
		SELECT seed_path AS path, 'seed' AS kind FROM publication_drive_destinations WHERE seed_path <> ''
		UNION SELECT file_path, 'file' FROM downloads WHERE file_path <> '' AND (? OR status = 'completed')
		UNION SELECT src, 'file' FROM pending_transfers
		UNION SELECT dst, 'file' FROM pending_transfers
	) held ORDER BY kind DESC, path`

func (c *CacheHolds) load(ctx context.Context, since time.Time, favorites bool) (*heldTorrents, error) {
	h := &heldTorrents{hashes: map[string]bool{}, names: map[string]bool{}, favNames: map[string]bool{}}
	err := c.eachPair(ctx, func(hash, name string) {
		h.hashes[hash], h.names[name] = true, true
	}, sqlHeldTorrents, since)
	if err != nil {
		return nil, err
	}
	h.paths, h.onDrive, err = c.loadPaths(ctx, true)
	if err != nil || !favorites {
		return h, err
	}
	err = c.eachPair(ctx, h.addFavorite,
		`SELECT name, COALESCE(info_hash, '') || ' ' || COALESCE(magnet, '') FROM favorites`)
	return h, err
}

// loadPaths lists the files and folders others keep, those on a Drive apart.
// unfinished: also what a download that did not finish wrote.
func (c *CacheHolds) loadPaths(ctx context.Context, unfinished bool) (paths, onDrive []string, err error) {
	if c == nil {
		return nil, nil, nil
	}
	drives := boundedfs.NewScoped(nil, nil)
	var seeds []string
	err = c.eachPair(ctx, func(path, kind string) {
		// Not each of the thousands of files on a Drive, which would take hours
		// of requests: its folder is enough, as a Drive has no links out of it.
		if kind == "seed" {
			seeds = append(seeds, path)
			drives.SetRoots(seeds)
		} else if drives.Holds(path) {
			onDrive = append(onDrive, path)
			return
		}
		paths = append(paths, path)
	}, sqlHeldPaths, unfinished)
	return paths, onDrive, err
}

func (c *CacheHolds) eachPair(ctx context.Context, add func(a, b string), query string, args ...any) error {
	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b string
		if err := rows.Scan(&a, &b); err != nil {
			return err
		}
		add(a, b)
	}
	return rows.Err()
}

// addFavorite holds a favourite by every identity it has: a stored hash can be
// a guess (RecoverViaSearch), so the name counts even when there is one.
func (h *heldTorrents) addFavorite(name, source string) {
	hash, magnet, _ := strings.Cut(source, " ")
	known := false
	if hash != "" {
		h.hashes[strings.ToLower(hash)], known = true, true
	}
	if m, err := metainfo.ParseMagnetUri(magnet); err == nil && !m.InfoHash.IsZero() {
		h.hashes[m.InfoHash.HexString()], known = true, true
	}
	h.names[name] = true
	key := normalizeEntryName(name)
	if key != "" {
		h.favNames[key] = true
	}
	if !known {
		h.nameless = append(h.nameless, key)
	}
}

// unidentified counts the favourites that no hash and no cache entry's name
// identify. Any entry could be theirs.
func (h *heldTorrents) unidentified(entries []CacheEntry) int {
	onDisk := make(map[string]bool, len(entries))
	for _, e := range entries {
		onDisk[normalizeEntryName(e.Path)] = true
	}
	n := 0
	for _, key := range h.nameless {
		if key == "" || !onDisk[key] {
			n++
		}
	}
	return n
}

// holds reports whether the entry called name, of any of these torrents, must stay.
func (h *heldTorrents) holds(name string, hashes []string) bool {
	for _, hash := range hashes {
		if h.hashes[hash] {
			return true
		}
	}
	return h.names[name] || h.names[strings.TrimSuffix(name, partSuffix)] || h.favNames[normalizeEntryName(name)]
}

// normalizeEntryName reduces a title to its letters and digits, of any script,
// without case or accents, so "Ação.2020" and "acao 2020" are the same.
func normalizeEntryName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, norm.NFKD.String(strings.TrimSuffix(name, partSuffix)))
}
