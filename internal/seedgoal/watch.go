package seedgoal

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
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
	DB       *sql.DB
	Started  time.Time
	Observe  func() map[string]Proof
	Read     func(string) (int64, bool)
	previous map[Key]sample
}

func (w *Watch) proofs() map[string]Proof {
	if w.Observe == nil {
		return nil
	}
	return w.Observe()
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
		start := now
		if partial && g.Growth != nil {
			start = *g.Growth
		} else if g.Until == nil && g.Unknown {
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
			if !last.IsZero() {
				start = last
			}
		}
		g.Stopped = &start
	}
	return "stopped"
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
	proofs := w.proofs()
	b.include(proofs)
	out := []View{}
	now := time.Now()
	for k, g := range b.goals {
		rows := b.sources[k]
		if hidden != nil && hidden(k.Hash, rows) {
			continue
		}
		p := proofs[k.Hash]
		valid := fold(g, rows, p, now)
		if g.Eligible == 0 || expired(g, now) {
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
	proofs := w.proofs()
	tx, err := w.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	b := batch{read: w.Read}
	if err := b.load(ctx, tx, true); err != nil {
		return nil, err
	}
	b.include(proofs)
	next := map[Key]sample{}
	due := alerts{}
	for k, g := range b.goals {
		p := proofs[k.Hash]
		rows := b.sources[k]
		valid := fold(g, rows, p, now)
		if expired(g, now) {
			delete(b.goals, k)
			continue
		}
		if g.Eligible == 0 {
			continue
		}
		valid = valid && p.Current != nil && p.Current()
		if valid {
			current := sample{at: now, handle: p.Handle, generation: g.Generation, uploaded: p.Uploaded, selected: g.Selected}
			g.credit(w.previous[k], current)
			next[k] = current
		}
		if g.state(rows, valid, now) == "stopped" && now.Sub(w.Started) >= 15*time.Minute {
			due.add(g, now)
		}
	}
	if err := save(ctx, tx, b.goals); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM seed_goals WHERE removed_at<=$1`, now.Add(-14*24*time.Hour)); err != nil {
		return nil, err
	}
	notices, err := due.insert(ctx, tx)
	if err != nil {
		return nil, err
	}
	for k := range next {
		if !proofs[k.Hash].Current() {
			return nil, errors.New("seed selection changed during measurement")
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	w.previous = next
	return notices, nil
}
