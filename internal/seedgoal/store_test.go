package seedgoal

import (
	"strings"
	"testing"
	"time"
)

func TestGoalFold(t *testing.T) {
	now := time.Now()
	k := Key{1, strings.Repeat("a", 40)}
	g := goal{Key: k, Generation: 1, Progress: progress{}, Unknown: true}
	a := Source{Index: 0, Size: 100, Done: true, Drive: true}
	b := Source{Index: 1, Size: 100, Bytes: 20, Drive: true}
	fold(&g, []Source{a, a}, Proof{}, now)
	if g.Size != 100 || g.Eligible != 2 || g.Reason != "seed_not_requested" {
		t.Fatal(g)
	}
	g.Uploaded = 105
	fold(&g, []Source{a, b}, Proof{}, now)
	if g.met() || len(g.Pending) != 1 {
		t.Fatal(g)
	}
	fold(&g, []Source{a}, Proof{}, now)
	if g.met() || g.Uploaded != 105 || g.Progress.unique() != 120 {
		t.Fatal(g)
	}
	g.Seconds = target
	if !g.met() {
		t.Fatal(g)
	}
	b.Done = true
	fold(&g, []Source{a, b, b}, Proof{}, now)
	if g.met() || g.Generation != 2 || g.Seconds != 0 || g.Size != 200 {
		t.Fatal(g)
	}
	fold(&g, []Source{a, b}, Proof{}, now)
	if g.Generation != 2 {
		t.Fatal(g)
	}
}
func TestGoalCutoffAndProof(t *testing.T) {
	g := goal{Generation: 1, Progress: progress{}}
	now := time.Now()
	a := Source{Index: 0, Done: true, Size: 10, Completed: new(time.Date(2026, 9, 26, 2, 59, 59, 0, time.UTC))}
	p := Proof{Lengths: map[int]int64{0: 10, 1: 10}, Valid: map[int]bool{1: true}, Handle: 1, Amigos: true}
	fold(&g, []Source{a}, p, now)
	if g.Eligible != 0 {
		t.Fatal(g)
	}
	a.Completed = nil
	if fold(&g, []Source{a}, p, now) {
		t.Fatal("wrong index")
	}
	p.Valid[0] = true
	if !fold(&g, []Source{a}, p, now) {
		t.Fatal("valid")
	}
	a.Archived = true
	if fold(&g, []Source{a}, p, now) {
		t.Fatal("archived")
	}
}
