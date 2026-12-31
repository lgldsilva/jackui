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
	q.take("slow")
	collect(t, client)
	if n := q.take("slow"); n != 0 {
		t.Fatalf("slow was asked %d times, want it skipped first", n)
	}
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

// One bad moment, an answer, another bad moment: not two in a row, even when
// the answer came while the others were silent.
func TestCollectCountsOnlySilenceInARow(t *testing.T) {
	q, client := newQuietJackett(t)
	collect(t, client)
	q.setMute("fast", "other")
	collect(t, client)
	q.setMute("slow")
	collect(t, client)
	q.take("slow")
	collect(t, client)
	if n := q.take("slow"); n != 1 {
		t.Fatalf("slow was asked %d times, want 1", n)
	}
}

// Most indexers do not even get their turn when Jackett hangs.
func TestCollectBlamesNoIndexerWhenJackettHangs(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/indexers/all/") {
			_, _ = fmt.Fprint(w, "<indexers>")
			for i := range 60 {
				_, _ = fmt.Fprintf(w, `<indexer id="i%d" configured="true"/>`, i)
			}
			_, _ = fmt.Fprint(w, "</indexers>")
			return
		}
		mu.Lock()
		asked[r.URL.Path]++
		mu.Unlock()
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	client := New(srv.URL, "test")
	for range 3 {
		_, _ = client.Collect(t.Context(), "Show", "", nil, Limits{Each: 60 * time.Millisecond, Total: 150 * time.Millisecond})
	}
	mu.Lock()
	defer mu.Unlock()
	client.quiet.mu.Lock()
	defer client.quiet.mu.Unlock()
	if len(asked) == 0 || len(client.quiet.state) != 0 {
		t.Fatalf("%d indexers blamed, %d asked", len(client.quiet.state), len(asked))
	}
}

func TestQuietIndexers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var q quietIndexers
		late := func(id string, started time.Time) { q.record(q.generation(), started, map[string]bool{id: true}) }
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
		q.record(q.generation(), time.Now(), map[string]bool{"a": false})
		if q.skip("a") {
			t.Fatal("it answered")
		}
		late("a", time.Now())
		time.Sleep(time.Second)
		late("a", time.Now())
		old := q.generation()
		q.clear()
		q.record(old, time.Now(), map[string]bool{"a": true})
		if q.skip("a") || len(q.state) != 0 {
			t.Fatal("another Jackett starts clean, whatever an older search saw")
		}
	})
}
