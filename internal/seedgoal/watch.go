package seedgoal

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

type View struct {
	InfoHash         string     `json:"infoHash"`
	Generation       int64      `json:"generation"`
	State            string     `json:"state"`
	Eligibility      string     `json:"eligibility"`
	HistoryUnknown   bool       `json:"historyUnknown"`
	RemainingSeconds int64      `json:"remainingSeconds"`
	RemainingRatio   *float64   `json:"remainingRatio"`
	Reason           string     `json:"reason"`
	StoppedSince     *time.Time `json:"stoppedSince"`
	AlertLevel       int        `json:"alertLevel"`
	RemovedAt        *time.Time `json:"removedAt"`
}

type Watch struct {
	DB           *sql.DB
	Started      time.Time
	Observe      func(map[string]bool) map[string]Proof
	HiddenActive func(context.Context, int, []string) (map[string]bool, error)
	Read         func(string) (int64, bool)
	previous     map[Key]sample
}

// heldHashes lists, per owner, the torrents some row still refers to.
func (b *batch) heldHashes() map[int64][]string {
	owners := map[int64][]string{}
	for k, rows := range b.sources {
		if slices.ContainsFunc(rows, func(r Source) bool { return !r.Gone }) {
			owners[k.Owner] = append(owners[k.Owner], k.Hash)
		}
	}
	return owners
}

// A detached obligation is not permission to inspect another owner's handle.
// Scope before discovery as even announce membership and sizes are evidence.
func (w *Watch) proofs(ctx context.Context, b *batch) (map[Key]Proof, error) {
	if w.Observe == nil {
		return nil, nil
	}
	wanted := map[string]bool{}
	out := map[Key]Proof{}
	for owner, hashes := range b.heldHashes() {
		var hidden map[string]bool
		if w.HiddenActive != nil {
			var err error
			hidden, err = w.HiddenActive(ctx, int(owner), hashes)
			if err != nil {
				return nil, err
			}
		}
		for _, hash := range hashes {
			if !hidden[hash] {
				wanted[hash] = true
				out[Key{owner, hash}] = Proof{}
			}
		}
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	observed := w.Observe(wanted)
	for k := range out {
		out[k] = observed[k.Hash]
	}
	return out, nil
}

func (g *goal) view(state string) View {
	eligibility := "confirmed"
	if g.Eligible == 1 {
		eligibility = "possible"
	}
	v := View{g.Hash, g.Generation, state, eligibility, g.Unknown, max(0, target-g.Seconds), g.remaining(), "", g.Stopped, g.Warned, g.Removed}
	if state == "stopped" {
		v.Reason = g.Reason
	}
	return v
}

func (g *goal) state(rows []Source, valid bool, now time.Time) string {
	if g.met() {
		if g.Met == nil {
			g.Met = new(now)
		}
		g.clearEpisode()
		return "fulfilled"
	}
	g.Met = nil
	if valid {
		g.clearEpisode()
		return "seeding"
	}
	partial := len(g.Pending) > 0 || len(g.Selected) == 0
	if partial && g.Stopped == nil && g.Removed == nil && (g.newPending || g.Growth == nil || now.Sub(*g.Growth) < time.Minute) && g.Reason == "unknown" {
		g.clearEpisode()
		return "downloading"
	}
	if g.Stopped == nil {
		start := g.stoppedSince(rows, partial, now)
		g.Stopped = &start
	}
	return "stopped"
}

func (g *goal) stoppedSince(rows []Source, partial bool, now time.Time) time.Time {
	if partial && g.Growth != nil {
		return *g.Growth
	}
	if g.LastValid != nil || g.Continuity != 0 || g.Until != nil || !g.Unknown {
		return now
	}
	return inferredStop(rows, now)
}

func inferredStop(rows []Source, now time.Time) time.Time {
	var last time.Time
	for _, r := range rows {
		at := r.Completed
		if r.Stop != nil {
			at = r.Stop
		}
		if at != nil && at.After(last) && at.Before(now) {
			last = *at
		}
	}
	if last.IsZero() {
		return now
	}
	return last
}

// List evaluates a consistent snapshot, including additions not seen by a tick.
func (w *Watch) List(ctx context.Context, owner int64, hidden func(string, []Source) bool) ([]View, error) {
	if owner <= 0 || w.DB == nil {
		return nil, errors.New("seed goals unavailable")
	}
	tx, err := w.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	b := batch{owner: owner, read: w.Read}
	if err := b.load(ctx, tx, false); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	now := time.Now()
	b.discardExpired(now)
	proofs, err := w.proofs(ctx, &b)
	if err != nil {
		return nil, err
	}
	b.include(proofs)
	out := []View{}
	for k, g := range b.goals {
		rows := b.sources[k]
		if hidden != nil && hidden(k.Hash, rows) {
			continue
		}
		p := proofs[k]
		valid := fold(g, rows, p, now)
		if g.Eligible == 0 {
			continue
		}
		state := g.state(rows, valid && p.Current != nil && p.Current(), now)
		out = append(out, g.view(state))
	}
	slices.SortFunc(out, func(a, b View) int { return strings.Compare(a.InfoHash, b.InfoHash) })
	return out, nil
}

func expired(g *goal, now time.Time) bool {
	return g.Removed != nil && now.Sub(*g.Removed) >= 14*24*time.Hour
}

func (w *Watch) Tick(ctx context.Context, now time.Time) ([]Notice, error) {
	// Bound the database work to less than the interval between ticks.
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	// An aborted tick breaks continuity even if the next one is nearby.
	var committed map[Key]sample
	defer func() { w.previous = committed }()
	tx, err := w.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	// The election and visibility checks must fit on the transaction's one
	// connection, including when the pool is already saturated.
	var elected bool
	if err := tx.QueryRowContext(ctx, "SELECT pg_try_advisory_xact_lock(hashtext($1))", "jackui.seedgoal").Scan(&elected); err != nil || !elected {
		return nil, err
	}
	ctx = dbutil.WithReader(ctx, tx)
	b := batch{read: w.Read}
	if err := b.load(ctx, tx, true); err != nil {
		return nil, err
	}
	b.discardExpired(now)
	proofs, err := w.proofs(ctx, &b)
	if err != nil {
		return nil, err
	}
	b.include(proofs)
	next, due := w.evaluate(&b, proofs, now)
	if err := save(ctx, tx, b.goals); err != nil {
		return nil, err
	}
	if err := pruneGoals(ctx, tx, now); err != nil {
		return nil, err
	}
	notices, err := due.insert(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := b.lockSelection(ctx, tx, next); err != nil {
		return nil, err
	}
	for k := range next {
		if !proofs[k].Current() {
			return nil, errors.New("seed selection changed during measurement")
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	committed = next
	return notices, nil
}

func pruneGoals(ctx context.Context, tx *sql.Tx, now time.Time) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM seed_goals WHERE removed_at<=$1`, now.Add(-14*24*time.Hour)); err != nil {
		return err
	}
	// A selection outside Amigos can leave a fence but never a ledger row.
	_, err := tx.ExecContext(ctx, `DELETE FROM seed_selection_fences WHERE (user_id,info_hash) IN (
 SELECT f.user_id,f.info_hash FROM seed_selection_fences f WHERE NOT EXISTS
 (SELECT 1 FROM seed_goals g WHERE g.user_id=f.user_id AND g.info_hash=f.info_hash)
 FOR UPDATE OF f SKIP LOCKED)`)
	return err
}

func (w *Watch) evaluate(b *batch, proofs map[Key]Proof, now time.Time) (map[Key]sample, alerts) {
	next := map[Key]sample{}
	due := alerts{}
	for k, g := range b.goals {
		p := proofs[k]
		rows := b.sources[k]
		valid := fold(g, rows, p, now)
		if g.Eligible == 0 {
			continue
		}
		valid = valid && p.Current != nil && p.Current()
		if valid {
			g.LastValid = new(now)
			current := sample{continuity: g.Continuity, at: now, handle: p.Handle, generation: g.Generation, uploaded: p.Uploaded, selected: g.Selected}
			g.credit(w.previous[k], current)
			next[k] = current
		} else if g.LastValid != nil {
			// Persist the break even if another primary clears the episode before we return.
			g.Continuity++
			g.LastValid = nil
		}
		if g.state(rows, valid, now) == "stopped" && now.Sub(w.Started) >= 15*time.Minute {
			due.add(g, now)
		}
	}
	return next, due
}

// At repeatable read, a locking read rejects rows changed since the snapshot.
// NOWAIT avoids waiting on a source writer which in turn needs the ledger.
func (b *batch) lockSelection(ctx context.Context, tx *sql.Tx, next map[Key]sample) error {
	if len(next) == 0 {
		return nil
	}
	var owners []int64
	var hashes []string
	drive := false
	for k := range next {
		owners = append(owners, k.Owner)
		hashes = append(hashes, k.Hash)
		drive = drive || slices.ContainsFunc(b.sources[k], func(r Source) bool { return r.Drive && r.SeedLink })
	}
	// Backfill pre-migration selections. ON CONFLICT at repeatable read also
	// rejects a key first inserted after our snapshot.
	const ensure = `INSERT INTO seed_selection_fences(user_id,info_hash) SELECT owner,hash
FROM unnest($1::bigint[],$2::text[]) AS k(owner,hash)
ORDER BY 1,2 ON CONFLICT DO NOTHING`
	const fence = `SELECT 1
FROM unnest($1::bigint[],$2::text[]) AS k(owner,hash)
JOIN seed_selection_fences f ON f.user_id=k.owner AND f.info_hash=k.hash FOR SHARE OF f NOWAIT`
	const local = `SELECT 1
FROM unnest($1::bigint[],$2::text[]) AS k(owner,hash)
JOIN downloads d ON d.user_id=k.owner AND lower(d.info_hash)=k.hash
 WHERE d.status='completed' FOR SHARE OF d NOWAIT`
	const intents = `SELECT 1
FROM unnest($1::bigint[],$2::text[]) AS k(owner,hash)
JOIN publication_intents i ON i.owner_id=k.owner AND split_part(i.source_path,'/',2)=k.hash
 WHERE i.state='remote_verified' AND i.seed_requested FOR SHARE OF i NOWAIT`
	if _, err := tx.ExecContext(ctx, ensure, owners, hashes); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fence, owners, hashes); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, local, owners, hashes); err != nil {
		return err
	}
	if drive {
		_, err := tx.ExecContext(ctx, intents, owners, hashes)
		return err
	}
	return nil
}
