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

// sighting is how one question to an indexer ended, and when.
type sighting struct {
	at   time.Time
	late bool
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

// record takes what one search saw of each indexer. An error is an answer too:
// it does not hold the search up. Parallel searches report when they end, so an
// older sighting can come after a newer one.
func (q *quietIndexers) record(gen int, started time.Time, seen map[string]sighting) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if gen != q.gen {
		return
	}
	if q.state == nil {
		q.state = map[string]quietState{}
	}
	for id, sight := range seen {
		q.state[id] = q.state[id].after(started, sight)
		if s := q.state[id]; s.until.After(time.Now()) && s.struck.Equal(sight.at) {
			slog.Info("jackett: skipping an indexer that does not answer", "indexer", id, "for", quietFor)
		}
	}
}

func (s quietState) after(started time.Time, sight sighting) quietState {
	if !sight.late {
		if sight.at.After(s.answered) {
			s.answered = sight.at
		}
		if sight.at.After(s.struck) {
			s.strikes, s.until = 0, time.Time{}
		}
		return s
	}
	parallel := !s.struck.IsZero() && !started.After(s.struck)
	if parallel || !sight.at.After(s.answered) {
		return s
	}
	s.strikes++
	s.struck = sight.at
	if s.strikes >= quietStrikes {
		s.until = s.struck.Add(quietFor)
	}
	return s
}

func (q *quietIndexers) clear() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state = nil
	q.gen++
}
