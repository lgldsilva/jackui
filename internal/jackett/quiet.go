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
	strikes int
	struck  time.Time
	until   time.Time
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

// record takes what one search saw: whether each indexer ran out of time. An
// error is an answer too: it does not hold the search up.
func (q *quietIndexers) record(gen int, started time.Time, late map[string]bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if gen != q.gen {
		return
	}
	if q.state == nil {
		q.state = map[string]quietState{}
	}
	for id, isLate := range late {
		if !isLate {
			delete(q.state, id)
			continue
		}
		s := q.state[id]
		if !s.struck.IsZero() && !started.After(s.struck) {
			continue // a parallel search already counted this moment
		}
		s.strikes++
		s.struck = time.Now()
		if s.strikes >= quietStrikes {
			s.until = s.struck.Add(quietFor)
			slog.Info("jackett: skipping an indexer that does not answer", "indexer", id, "for", quietFor)
		}
		q.state[id] = s
	}
}

func (q *quietIndexers) clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state = nil
	q.gen++
}
