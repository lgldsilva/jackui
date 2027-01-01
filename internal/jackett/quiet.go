package jackett

import (
	"log/slog"
	"sync"
	"time"
)

const (
	// quietStrikes is how many searches in a row an indexer may leave
	// unanswered before Collect stops waiting for it.
	quietStrikes = 2
	quietFor     = 30 * time.Minute
)

type quietState struct {
	strikes  int
	struck   time.Time
	until    time.Time
	answered time.Time
}

// quietIndexers remembers the indexers that keep running out of time. Each one
// holds a search slot for the whole limit, and a few of them double the wait.
type quietIndexers struct {
	mu    sync.Mutex
	state map[string]quietState
	gen   int // the Jackett these belong to
}

func (q *quietIndexers) generation() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.gen
}

func (q *quietIndexers) skip(id string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return time.Now().Before(q.state[id].until)
}

// answered notes an answer as soon as it comes, so that it falls between the
// silences parallel searches saw before and after it. An error counts too: it
// does not hold the search up.
func (q *quietIndexers) answered(gen int, id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if gen != q.gen {
		return
	}
	q.set(id, quietState{answered: time.Now()})
}

// blame counts the silences of one search, which only its end can judge: each
// indexer and when it ran out of time.
func (q *quietIndexers) blame(gen int, started time.Time, silent map[string]time.Time) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if gen != q.gen {
		return
	}
	for id, at := range silent {
		s := q.state[id]
		parallel := !s.struck.IsZero() && !started.After(s.struck)
		if parallel || !at.After(s.answered) {
			continue
		}
		s.strikes++
		s.struck = at
		if s.strikes >= quietStrikes {
			s.until = at.Add(quietFor)
			slog.Info("jackett: skipping an indexer that does not answer", "indexer", id, "for", quietFor)
		}
		q.set(id, s)
	}
}

func (q *quietIndexers) set(id string, s quietState) {
	if q.state == nil {
		q.state = map[string]quietState{}
	}
	q.state[id] = s
}

func (q *quietIndexers) clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state = nil
	q.gen++
}
