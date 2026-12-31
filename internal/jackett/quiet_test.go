package jackett

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// quietJackett serves "fast", "other" and "slow"; it counts the questions to
// each, and slow answers only while awake says so.
type quietJackett struct {
	mu    sync.Mutex
	asked map[string]int
	mute  map[string]bool
}

func (q *quietJackett) take(id string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := q.asked[id]
	q.asked[id] = 0
	return n
}

func (q *quietJackett) setMute(ids ...string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.mute = map[string]bool{}
	for _, id := range ids {
		q.mute[id] = true
	}
}

func newQuietJackett(t *testing.T) (*quietJackett, *Client) {
	t.Helper()
	q := &quietJackett{asked: map[string]int{}}
	q.setMute("slow")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/indexers/all/") {
			_, _ = fmt.Fprint(w, `<indexers><indexer id="slow" configured="true"/><indexer id="fast" configured="true"/><indexer id="other" configured="true"/></indexers>`)
			return
		}
		id := strings.Split(strings.SplitN(r.URL.Path, "/indexers/", 2)[1], "/")[0]
		q.mu.Lock()
		q.asked[id]++
		mute := q.mute[id]
		q.mu.Unlock()
		if mute {
			<-r.Context().Done()
			return
		}
		_, _ = fmt.Fprint(w, `{"Results":[]}`)
	}))
	t.Cleanup(srv.Close)
	return q, New(srv.URL, "test")
}

var quickLimits = Limits{Each: 60 * time.Millisecond, Total: 5 * time.Second}

func collect(t *testing.T, c *Client, indexers ...string) {
	t.Helper()
	_, _ = c.Collect(t.Context(), "Show", "", indexers, quickLimits)
}

func TestCollectSkipsAnIndexerThatKeepsRunningOutOfTime(t *testing.T) {
	q, client := newQuietJackett(t)
	collect(t, client)
	collect(t, client)
	if n := q.take("slow"); n != 2 {
		t.Fatalf("slow was asked %d times, want 2 before it is skipped", n)
	}
	q.take("fast")
	collect(t, client)
	if slow, fast := q.take("slow"), q.take("fast"); slow != 0 || fast != 1 {
		t.Fatalf("slow asked %d times, fast %d; want 0 and 1", slow, fast)
	}
	collect(t, client, "slow", "fast")
	if n := q.take("slow"); n != 1 {
		t.Fatalf("an indexer named by the caller was asked %d times, want 1", n)
	}
}

func TestCollectForgetsAnIndexerThatAnswersAgain(t *testing.T) {
	q, client := newQuietJackett(t)
	collect(t, client)
	collect(t, client)
	q.setMute()
	collect(t, client, "slow")
	q.take("slow")
	collect(t, client)
	if n := q.take("slow"); n != 1 {
		t.Fatalf("slow answered but was asked %d times, want 1", n)
	}
}

func TestCollectBlamesNoIndexerWhenMostAreSilent(t *testing.T) {
	q, client := newQuietJackett(t)
	q.setMute("slow", "other")
	for range 3 {
		collect(t, client)
	}
	if n := q.take("slow"); n != 3 {
		t.Fatalf("slow was asked %d times while Jackett itself was slow, want 3", n)
	}
}

func TestQuietIndexers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q quietIndexers
		late := func(id string, started time.Time) { q.record(started, map[string]bool{id: true}) }
		start := time.Now()
		late("a", start)
		late("a", start) // the same slow moment, seen by a parallel search
		if q.skip("a") {
			t.Fatal("one slow moment is not enough")
		}
		time.Sleep(time.Second)
		late("a", time.Now())
		if !q.skip("a") || q.skip("b") {
			t.Fatal("want only a skipped after two slow searches")
		}
		time.Sleep(quietFor + time.Second)
		if q.skip("a") {
			t.Fatal("it must be tried again later")
		}
		late("a", time.Now())
		if !q.skip("a") {
			t.Fatal("still silent: skipped again at once")
		}
		q.record(time.Now(), map[string]bool{"a": false})
		if q.skip("a") {
			t.Fatal("it answered")
		}
		late("a", time.Now())
		time.Sleep(time.Second)
		late("a", time.Now())
		q.clear()
		if q.skip("a") {
			t.Fatal("another Jackett starts clean")
		}
	})
}
