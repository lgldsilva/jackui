package transfer

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func (t *Tracker) sortedPaths() []string {
	out := t.MovingPaths()
	slices.Sort(out)
	return out
}

// The paths count from the call that creates the job, in the queue and through a
// cancel, until its work is over.
func TestMovingPaths_FromSubmitUntilTheWorkEnds(t *testing.T) {
	tr := New(1)
	gate, running := make(chan struct{}), make(chan struct{})
	ended := make(chan struct{})
	first := tr.SubmitFor(1, "a", "local-move", 1, 1, func(*Job) { close(running); <-gate }, "/src/a", "/dst/./a")
	<-running
	tr.SubmitFor(2, "b", "promote", 1, 1, func(j *Job) { j.Done(); close(ended) }, "/src/b", "", "/dst/b")
	want := []string{"/dst/a", "/dst/b", "/src/a", "/src/b"}
	if got := tr.sortedPaths(); !slices.Equal(got, want) {
		t.Fatalf("paths = %v, want %v", got, want)
	}
	tr.Cancel(first.ID(), 1, false)
	if got := tr.sortedPaths(); !slices.Equal(got, want) {
		t.Errorf("after a cancel paths = %v, want %v: the copy still runs", got, want)
	}
	raw, err := json.Marshal(tr.List(0, true))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "/src") || strings.Contains(string(raw), "/dst") {
		t.Errorf("paths leak into the list: %s", raw)
	}
	close(gate)
	<-ended
	for end := time.Now().Add(5 * time.Second); len(tr.MovingPaths()) > 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("paths left = %v", tr.MovingPaths())
		}
	}
}

func TestMovingPaths_StartedJobUntilDoneOrFail(t *testing.T) {
	tr := New()
	for name, end := range map[string]func(*Job){"done": (*Job).Done, "failed": func(j *Job) { j.Fail(errors.New("x")) }} {
		j := tr.StartFor(1, "a", "promote", 1, 1, "/src/a")
		j.Moves("/dst/a")
		if got := tr.sortedPaths(); !slices.Equal(got, []string{"/dst/a", "/src/a"}) {
			t.Errorf("%s: paths = %v", name, got)
		}
		end(j)
		if got := tr.MovingPaths(); len(got) != 0 {
			t.Errorf("%s: paths left = %v", name, got)
		}
	}
}

func TestHold(t *testing.T) {
	tr := New()
	release := tr.Hold("/src/a")
	if got := tr.MovingPaths(); !slices.Equal(got, []string{"/src/a"}) {
		t.Errorf("paths = %v", got)
	}
	release()
	release()
	if got := tr.MovingPaths(); len(got) != 0 {
		t.Errorf("paths left = %v", got)
	}

	var none *Tracker
	none.Hold("/src/a")()
	none.StartFor(1, "a", "promote", 1, 1, "/src/a").Moves("/dst/a")
	if none.MovingPaths() != nil {
		t.Error("a nil tracker holds nothing")
	}
}

// While files are being deleted no move gets a path, by any of the ways in.
func TestFreeze(t *testing.T) {
	(*Tracker)(nil).Freeze()()
	tr := New(1)
	job := tr.Start("j", "promote", 1, 1)
	release := tr.Freeze()
	done := make(chan struct{})
	for _, begin := range []func(){
		func() { tr.Hold("/a") }, func() { job.Moves("/b") }, func() { tr.StartFor(1, "x", "promote", 1, 1, "/c") },
		func() { tr.SubmitFor(1, "x", "promote", 1, 1, func(j *Job) { j.Done() }, "/d") },
	} {
		go func() { begin(); done <- struct{}{} }()
	}
	select {
	case <-done:
		t.Error("a move started")
	case <-time.After(50 * time.Millisecond):
	}
	if got := tr.MovingPaths(); len(got) != 0 {
		t.Errorf("paths = %v", got)
	}
	release()
	for range 4 {
		<-done
	}
	if got := tr.sortedPaths(); len(got) < 3 {
		t.Errorf("then paths = %v", got)
	}
}
