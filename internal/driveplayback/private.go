package driveplayback

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// holds: the folder of a private destination belongs to the account it is
// reserved to. One nobody holds is an administrator's.
func (g *Guard) holds(ctx context.Context, user int, folder string) (bool, error) {
	var ok bool
	err := g.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM publication_user_folders WHERE folder = $1 AND user_id = $2)`,
		folder, user).Scan(&ok)
	return ok, err
}

const sqlPublished = `SELECT DISTINCT target_account_id, destination_id FROM publication_intents
	WHERE owner_id = $1 AND state = 'remote_verified' AND `

// published: a copy of one's own already on Drive opens the file even while it
// is another account's private copy that is seeded here. Only a seeded copy has
// a downloads row, so owns does not see it.
func (g *Guard) published(ctx context.Context, q question) (bool, error) {
	lower, _ := spellings(q.target)
	where, args := `source_path IN ($2, $3)`, []any{q.user, fmt.Sprintf("swarm/%s/%d", lower, q.target.file), fmt.Sprintf("torrent/%s/%d", lower, q.target.file)}
	if q.target.art {
		where, args = `(source_path LIKE $2 OR source_path LIKE $3)`, []any{q.user, "swarm/" + lower + "/%", "torrent/" + lower + "/%"}
	}
	dests, err := queryAll(ctx, g.DB, sqlPublished+where, func(r *sql.Rows) (d destination, err error) {
		return d, r.Scan(&d.account, &d.logical)
	}, args...)
	if err != nil {
		return false, err
	}
	var outage error
	for _, d := range dests {
		err := g.grants.Authorize(ctx, publicationintent.Authorization{PrincipalID: int64(q.user), AccountID: d.account, DestinationID: d.logical})
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, publicationintent.ErrAuthorizationRefused) {
			outage = err
		}
	}
	return false, outage
}

// activeFor is how long one reading of the active torrents' rows is reused:
// the Downloads page of every user polls the list.
const activeFor = 5 * time.Second

// activeRows remembers, per active torrent, who has it and whether it is here
// only as private copies.
type activeRows struct {
	mu    sync.Mutex
	until time.Time
	known map[string]privateOnly
}

type privateOnly struct {
	only   bool // every finished or queued row is a private Drive copy
	owners map[int]bool
}

// The folder stands for the files of a seeded pack.
const sqlActiveRows = `SELECT DISTINCT lower(info_hash), user_id,
	CASE WHEN keep_seeding OR COALESCE(linked, 0) <> 0 THEN regexp_replace(file_path, '[^/]+$', '') ELSE '' END
	FROM downloads WHERE info_hash = ANY($1)`

// HiddenActive returns the torrents, among the active ones, that this account
// must not learn about: they are here only as private copies of others. When
// that cannot be told, all of them.
func (g *Guard) HiddenActive(ctx context.Context, user int, hashes []string) map[string]bool {
	hidden, err := g.CheckHiddenActive(ctx, user, hashes)
	if err != nil {
		slog.WarnContext(ctx, "drive playback: active torrents not checked, hiding them", "err", err)
	}
	return hidden
}

// CheckHiddenActive also reports lookup failures: a measurement must abort
// instead of treating an unavailable visibility check as a stopped seed.
func (g *Guard) CheckHiddenActive(ctx context.Context, user int, hashes []string) (map[string]bool, error) {
	if len(hashes) == 0 || privateroots.Default.Empty() {
		return nil, nil
	}
	hidden := map[string]bool{}
	known, err := g.activePrivate(ctx, hashes)
	for _, h := range hashes {
		p, ok := known[strings.ToLower(h)]
		if !ok || p.only && !p.owners[user] {
			hidden[h] = true
		}
	}
	if len(hidden) == 0 {
		return nil, err
	}
	ok, adminErr := g.admin(ctx, user)
	if ok {
		return nil, err
	}
	return hidden, errors.Join(err, adminErr)
}

func (g *Guard) activePrivate(ctx context.Context, hashes []string) (map[string]privateOnly, error) {
	// A transaction must not wait on a cache refill that needs its connection,
	// or expose its snapshot through the shared cache.
	if dbutil.ReaderFrom(ctx, g.DB) != g.DB {
		return g.readActivePrivate(ctx, hashes)
	}
	g.active.mu.Lock()
	defer g.active.mu.Unlock()
	if g.active.covers(hashes) {
		return g.active.known, nil
	}
	known, err := g.readActivePrivate(ctx, hashes)
	if err == nil {
		g.active.known, g.active.until = known, time.Now().Add(activeFor)
	}
	return known, err
}

func (g *Guard) readActivePrivate(ctx context.Context, hashes []string) (map[string]privateOnly, error) {
	known := make(map[string]privateOnly, len(hashes))
	spelled := make([]string, 0, 2*len(hashes))
	for _, h := range hashes {
		lower := strings.ToLower(h)
		known[lower] = privateOnly{owners: map[int]bool{}}
		spelled = append(spelled, lower, strings.ToUpper(h))
	}
	type holder struct {
		hash, dir string
		user      int
	}
	rows, err := queryAll(ctx, dbutil.ReaderFrom(ctx, g.DB), sqlActiveRows, func(r *sql.Rows) (x holder, err error) {
		return x, r.Scan(&x.hash, &x.user, &x.dir)
	}, spelled)
	if err != nil {
		return nil, err
	}
	shared := map[string]bool{}
	for _, x := range rows {
		p := known[x.hash]
		p.owners[x.user] = true
		if x.dir == "" || !privateroots.Default.Holds(x.dir) {
			shared[x.hash] = true
		}
		p.only = !shared[x.hash]
		known[x.hash] = p
	}
	return known, nil
}

func (a *activeRows) covers(hashes []string) bool {
	if time.Now().After(a.until) {
		return false
	}
	for _, h := range hashes {
		if _, ok := a.known[strings.ToLower(h)]; !ok {
			return false
		}
	}
	return true
}
