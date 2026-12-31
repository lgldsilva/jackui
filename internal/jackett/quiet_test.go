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

// collect searches with at least one indexer that answers.
func collect(t *testing.T, c *Client, indexers ...string) {
	t.Helper()
	if _, err := c.Collect(t.Context(), "Show", "", indexers, quickLimits); err != nil {
		t.Fatal(err)
	}
}

func TestCollectSkipsAnIndexerThatKeepsRunningOutOfTime(t *testing.T) {
	q, client := newQuietJackett(t)
	collect(t, client)
	collect(t, client)
	if n := q.take("slow"); n != 2 {
		t.Fatalf("slow was asked %d times, want 2 before it is skipped", n)
	}
	q.take("fast")
	if _, err := client.Collect(t.Context(), "Show", "", nil, quickLimits); err != nil {
		t.Fatal(err)
	}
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

// Most indexers do not even get their turn when Jackett hangs, so they say
// nothing about it: only the asked ones count.
func TestCollectBlamesNoIndexerWhenJackettHangs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/indexers/all/") {
			_, _ = fmt.Fprint(w, "<indexers>")
			for i := range 60 {
				_, _ = fmt.Fprintf(w, `<indexer id="i%d" configured="true"/>`, i)
			}
			_, _ = fmt.Fprint(w, "</indexers>")
			return
		}
		if strings.Contains(r.URL.Path, "/indexers/i0/") {
			_, _ = fmt.Fprint(w, `{"Results":[]}`)
			return
		}
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	client := New(srv.URL, "test")
	for range 3 {
		// i0 may not get its turn: the outcome of each search does not matter.
		_, _ = client.Collect(t.Context(), "Show", "", nil, Limits{Each: 60 * time.Millisecond, Total: 150 * time.Millisecond})
	}
	for i := range 60 {
		if client.quiet.skip(fmt.Sprintf("i%d", i)) {
			t.Fatalf("i%d is skipped", i)
		}
	}
}

func TestQuietIndexers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := New("http://one", "k")
		q := &client.quiet
		silent := func(started, at time.Time) {
			q.blame(q.generation(), started, map[string]time.Time{"a": at})
		}
		late := func() { time.Sleep(time.Second); silent(time.Now().Add(-time.Millisecond), time.Now()) }
		want := func(skipped bool, why string) {
			t.Helper()
			if q.skip("a") != skipped {
				t.Fatalf("skipped %v: %s", !skipped, why)
			}
		}
		start := time.Now()
		time.Sleep(time.Second)
		silent(start, time.Now())
		silent(start, time.Now())
		want(false, "one slow moment, seen by two parallel searches")
		late()
		want(true, "two slow searches")
		time.Sleep(29 * time.Minute)
		want(true, "not yet half an hour")
		time.Sleep(time.Minute)
		want(false, "tried again after half an hour")
		late()
		want(true, "still silent: skipped at once")
		q.answered(q.generation(), "a")
		want(false, "it answered")

		// A search that ends late reports a silence older than the last answer.
		start = time.Now()
		time.Sleep(time.Second)
		old := time.Now()
		time.Sleep(time.Second)
		q.answered(q.generation(), "a")
		silent(start, old)
		late()
		want(false, "the answer came between the two silences")
		late()
		want(true, "two in a row since the answer")

		gen := q.generation()
		client.SetEndpoint("http://two", "k")
		want(false, "another Jackett")
		time.Sleep(time.Second)
		q.blame(gen, time.Now(), map[string]time.Time{"a": time.Now()})
		q.answered(gen, "a")
		if len(q.state) != 0 {
			t.Fatal("a search on the old Jackett says nothing of the new one")
		}
	})
}

// One of two parallel searches hears the answer but is still waiting for
// another indexer when the first one ends.
func TestCollectNotesAnAnswerBeforeTheSearchEnds(t *testing.T) {
	q, client := newQuietJackett(t)
	collect(t, client)
	q.setMute("other")
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = client.Collect(t.Context(), "Show", "", nil, Limits{Each: 2 * time.Second, Total: 5 * time.Second})
	}()
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		client.quiet.mu.Lock()
		heard := !client.quiet.state["slow"].answered.IsZero()
		client.quiet.mu.Unlock()
		if heard {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the answer was not noted while the search went on")
		}
	}
	q.setMute("slow", "other")
	client.quiet.blame(client.quiet.generation(), time.Now(), map[string]time.Time{"slow": time.Now()})
	if client.quiet.skip("slow") {
		t.Fatal("skipped although it answered between the two silences")
	}
	<-done
}

// With nobody answering there is no proof that the silent one is to blame, and
// skipping it would leave only the broken one.
func TestCollectBlamesNoIndexerWhenNoneAnswers(t *testing.T) {
	client := jackettWith(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	for range 3 {
		if _, err := client.Collect(t.Context(), "Show", "", nil, quickLimits); err == nil {
			t.Fatal("want an error")
		}
	}
	if client.quiet.skip("slow") {
		t.Fatal("slow is skipped")
	}
}

func TestCollectWithoutALimitPerIndexer(t *testing.T) {
	client := jackettWith(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, `{"Results":[{"Title":"Show"}]}`) })
	if got, err := client.Collect(t.Context(), "Show", "", []string{"fast"}, Limits{Total: 5 * time.Second}); err != nil || len(got) != 1 {
		t.Fatalf("got %v, err %v", got, err)
	}
}
