package driveplayback

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// driveCopy is one file on Drive this node may read the content from, and the
// destinations whose grant opens it.
type driveCopy struct {
	path  string
	dests []destination
}

// row is one finished download of the torrent.
type row struct {
	user         int
	file         int
	keep, linked bool
	path         string
}

const (
	sqlFileRows = `SELECT user_id, file_index, keep_seeding, COALESCE(linked, 0) <> 0, file_path FROM downloads
		WHERE info_hash IN ($1, $2) AND status = 'completed' AND file_path <> '' AND file_index IN ($3, $4)
		ORDER BY file_index DESC, id`
	// One row per folder of a seeded pack, whatever its number of files.
	sqlArtRows = `SELECT DISTINCT user_id, 0, keep_seeding, COALESCE(linked, 0) <> 0,
		CASE WHEN keep_seeding THEN regexp_replace(file_path, '[^/]+$', '') ELSE file_path END FROM downloads
		WHERE info_hash IN ($1, $2) AND status = 'completed' AND file_path <> ''`

	// Which destinations seeded these files, by the path they are seeded from.
	sqlFileSeeds = `SELECT DISTINCT d.file_path, COALESCE(i.target_account_id, ''), COALESCE(i.destination_id, '')
		FROM downloads d LEFT JOIN publication_intents i ON i.seed_download_id = d.id
		WHERE d.keep_seeding AND d.file_path = ANY($1)`
	sqlArtSeeds = `SELECT DISTINCT regexp_replace(d.file_path, '[^/]+$', ''), COALESCE(i.target_account_id, ''), COALESCE(i.destination_id, '')
		FROM downloads d LEFT JOIN publication_intents i ON i.seed_download_id = d.id
		WHERE d.keep_seeding AND d.info_hash IN ($1, $2) AND d.status = 'completed'`
)

// errNoSource: an active handle nobody recorded the storage of may read
// anything.
var errNoSource = errors.New("the source of an active torrent is unknown")

func spellings(t target) (lower, upper string) {
	lower = t.hash.HexString()
	return lower, strings.ToUpper(lower)
}

func (g *Guard) rows(ctx context.Context, t target) ([]row, error) {
	lower, upper := spellings(t)
	query, args := sqlFileRows, []any{lower, upper, t.file, downloads.FileIndexWholeTorrent}
	if t.art {
		query, args = sqlArtRows, []any{lower, upper}
	}
	return queryAll(ctx, g.DB, query, func(r *sql.Rows) (x row, err error) {
		return x, r.Scan(&x.user, &x.file, &x.keep, &x.linked, &x.path)
	}, args...)
}

// copiesOf finds the Drive copies of the target, or the ones remembered when
// none is left. A torrent without any costs one indexed query.
func (g *Guard) copiesOf(ctx context.Context, t target) ([]driveCopy, error) {
	rows, err := g.rows(ctx, t)
	if err != nil {
		return nil, err
	}
	read, err := g.readBy(t)
	if err != nil {
		return nil, err
	}
	paths, err := g.drivePaths(ctx, t, rows, read)
	if err != nil {
		return nil, err
	}
	present, confirmed := g.here(paths)
	if len(present) == 0 {
		if t.art {
			return nil, nil
		}
		return g.recent.get(t), nil
	}
	copies, err := g.resolve(ctx, t, present)
	if err != nil || t.art {
		return copies, err
	}
	var sure []driveCopy
	for _, c := range copies {
		if confirmed[c.path] {
			sure = append(sure, c)
		}
	}
	if len(sure) > 0 && !g.recent.put(t, sure) {
		return nil, errors.New("too many Drive files in play")
	}
	return copies, nil
}

// readBy lists the finished files the active handle reads for the target.
func (g *Guard) readBy(t target) ([]string, error) {
	if t.art {
		paths, ok := g.Streamer.SourcePaths(t.hash)
		if !ok {
			return nil, errNoSource
		}
		return paths, nil
	}
	switch src := g.Streamer.SourcePath(t.hash, t.file); src.State {
	case streamer.SourceUnknown:
		return nil, errNoSource
	case streamer.SourceDisk:
		return []string{src.Path}, nil
	}
	return nil, nil
}

// drivePaths picks what is Drive's: the seeded rows, the linked rows that point
// at Drive, and what the handle reads from there without a plain download to
// explain it (the handle outlives the seed).
func (g *Guard) drivePaths(ctx context.Context, t target, rows []row, read []string) ([]string, error) {
	doubtful := doubtfulPaths(t, rows, read)
	if len(doubtful) > 0 {
		if err := g.learnAbout(ctx, doubtful); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, r := range rows {
		if r.keep {
			out = append(out, r.path)
			g.drive.addFiles(r.path)
		}
	}
	for _, p := range doubtful {
		if g.drive.holds(p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// doubtfulPaths are Drive copies only if the path is Drive's.
func doubtfulPaths(t target, rows []row, read []string) (out []string) {
	for _, r := range rows {
		if r.linked && !r.keep {
			out = append(out, r.path)
		}
	}
	folders := map[string]bool{}
	for _, p := range read {
		// For the picture of a pack, one file stands for its folder.
		if t.art && folders[filepath.Dir(p)] || accounted(rows, p) {
			continue
		}
		folders[filepath.Dir(p)] = true
		out = append(out, p)
	}
	return out
}

// accounted: a seeded row already counts as the copy, and a plain download that
// put the file there makes it no copy at all, even inside a Drive folder.
func accounted(rows []row, path string) bool {
	for _, r := range rows {
		if (r.keep || !r.linked) && within(r.path, path) {
			return true
		}
	}
	return false
}

// learnAbout refreshes what is known of the Drive before judging these paths.
func (g *Guard) learnAbout(ctx context.Context, paths []string) error {
	if !g.drive.ready() {
		return g.drive.learn(ctx, g.DB) // the start-up read failed: do not guess
	}
	if _, err := g.drive.destinations(ctx, g.DB); err != nil {
		return err
	}
	seeds, err := g.seeds(ctx, sqlFileSeeds, paths)
	if err != nil {
		return err
	}
	for path := range seeds {
		g.drive.addFiles(path)
	}
	return nil
}

// here drops the copies this node does not have. On the primary a copy counts
// even while its mount is away; an edge that cannot tell refuses, but does not
// remember.
func (g *Guard) here(paths []string) (present []string, confirmed map[string]bool) {
	confirmed = make(map[string]bool, len(paths))
	for _, p := range paths {
		state := found
		if g.Edge {
			state = g.presence.of(p)
		}
		if state == absent {
			continue
		}
		present = append(present, p)
		confirmed[p] = state == found
	}
	return present, confirmed
}

// seeds maps a seeded path to the destinations of the publications behind it:
// an empty list when no publication is linked to the row any more.
func (g *Guard) seeds(ctx context.Context, query string, args ...any) (map[string][]destination, error) {
	type link struct {
		path string
		dest destination
	}
	links, err := queryAll(ctx, g.DB, query, func(r *sql.Rows) (x link, err error) {
		return x, r.Scan(&x.path, &x.dest.account, &x.dest.logical)
	}, args...)
	if err != nil {
		return nil, err
	}
	out := map[string][]destination{}
	for _, l := range links {
		out[l.path] = append(out[l.path], nonEmpty(l.dest)...)
	}
	return out, nil
}

func nonEmpty(d destination) []destination {
	if d.logical == "" {
		return nil
	}
	return []destination{d}
}

// resolve finds whose grant opens each copy: the publication that seeds the
// file, or else the closest destination mounted above it.
func (g *Guard) resolve(ctx context.Context, t target, paths []string) ([]driveCopy, error) {
	all, err := g.drive.destinations(ctx, g.DB)
	if err != nil {
		return nil, err
	}
	seeds, err := g.seeds(ctx, sqlFileSeeds, paths)
	if err != nil {
		return nil, err
	}
	if t.art {
		lower, upper := spellings(t)
		folders, err := g.seeds(ctx, sqlArtSeeds, lower, upper)
		if err != nil {
			return nil, err
		}
		for path, dests := range folders {
			seeds[path] = append(seeds[path], dests...)
		}
	}
	out := make([]driveCopy, 0, len(paths))
	for _, p := range paths {
		out = append(out, driveCopy{path: p, dests: destinationsOf(p, seeds[p], all)})
	}
	return out, nil
}

// destinationsOf: several publications may be linked to one row; only those
// mounted above the file sent it there. A publication whose destination was
// deleted still answers for the file: nobody holds a grant to it.
func destinationsOf(path string, linked, all []destination) []destination {
	if len(linked) == 0 {
		return closest(all, path)
	}
	if len(linked) == 1 {
		return linked
	}
	var above []destination
	for _, l := range linked {
		for _, d := range all {
			if d.account == l.account && d.logical == l.logical && within(d.root, path) {
				above = append(above, d)
			}
		}
	}
	if len(above) > 0 {
		return above
	}
	return linked
}

// ownRows is every finished download of the user that is not a Drive copy.
func ownRows(rows []row, user int, isDrive func(string) bool) (own []row) {
	for _, r := range rows {
		drive := r.keep || r.linked && isDrive(r.path)
		if r.user == user && !drive && filepath.IsAbs(r.path) {
			own = append(own, r)
		}
	}
	return own
}
