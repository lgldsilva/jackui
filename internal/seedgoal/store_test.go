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

func TestGoalStableWholeAndPendingDrive(t *testing.T) {
	g := goal{Progress: progress{}, Generation: 1}
	now := time.Now()
	p := Proof{Lengths: map[int]int64{0: 5, 1: 5}, Total: 10}
	whole := Source{Index: -2, Done: true, Size: 10}
	fold(&g, []Source{whole}, p, now)
	g.Seconds = target
	fold(&g, []Source{whole}, p, now)
	if g.Generation != 1 || !g.met() {
		t.Fatal("repeated whole", g)
	}
	b := Source{Index: 2, Drive: true, Bytes: 1, Size: 4}
	fold(&g, []Source{b}, Proof{}, now)
	if got := g.state([]Source{b}, false, now); got != "downloading" {
		t.Fatal(got)
	}
}

func TestGoalAbandonedAddition(t *testing.T) {
	g := goal{Generation: 1, Progress: progress{}, Selected: []int{0}, Seconds: target}
	g.Progress.add(0, 100, 100)
	now := time.Now()
	fold(&g, []Source{{Index: 1, Size: 50, Bytes: 30, Gone: true}}, Proof{}, now)
	if !g.met() || g.Progress.unique() != 130 {
		t.Fatal(g)
	}
}

func TestGoalNoDuplicateAfterReattach(t *testing.T) {
	now := time.Now()
	g := goal{Generation: 1, Progress: progress{}}
	a := Source{Index: 1, Size: 50, Bytes: 30, Gone: true}
	fold(&g, []Source{a}, Proof{}, now)
	g.Stopped = new(now)
	g.Warned = 1
	a.Gone = false
	a.Bytes = 10
	fold(&g, []Source{a}, Proof{}, now.Add(4*time.Hour))
	if g.Warned != 1 || g.Stopped == nil || g.Removed != nil {
		t.Fatal(g)
	}
}

func TestGoalWholeExpansionAfterProgress(t *testing.T) {
	g := goal{Progress: progress{0: 10}, Selected: []int{0}, Generation: 1, Seconds: target, Size: 10}
	now := time.Now()
	r := Source{Index: -2, Size: 30, Bytes: 30}
	fold(&g, []Source{r}, Proof{}, now)
	r.Done = true
	fold(&g, []Source{r}, Proof{}, now)
	if g.met() || g.Generation != 2 {
		t.Fatal(g)
	}
}

func TestGoalWholeSampleGrowthAndScope(t *testing.T) {
	now := time.Now()
	g := goal{Progress: progress{0: 1}, Generation: 1}
	r := Source{Index: -2, Size: 100, Bytes: 7, Files: map[int]int64{0: 7}}
	fold(&g, []Source{r}, Proof{}, now)
	if g.Progress[0] != 7 || g.Growth == nil {
		t.Fatal(g)
	}
	r.Bytes = 6
	r.Files[0] = 6
	fold(&g, []Source{r}, Proof{}, now.Add(time.Hour))
	if !g.Growth.Equal(now) {
		t.Fatal(g)
	}
}

func TestGoalPendingBeforeTick(t *testing.T) {
	now := time.Now()
	g := goal{Progress: progress{0: 10}, Generation: 1, Selected: []int{0}, Growth: new(now.Add(-24 * time.Hour)), Seconds: target}
	rows := []Source{{Index: 0, Size: 10, Done: true}, {Index: 1, Drive: true, Size: 20}}
	fold(&g, rows, Proof{}, now)
	if g.state(rows, false, now) != "downloading" || g.Stopped != nil {
		t.Fatal(g)
	}
}

func TestGoalPermutation(t *testing.T) {
	a := Source{Index: 1, Size: 20, Done: true, Linked: true}
	b := Source{Index: 1, Size: 20, Done: true, Drive: true}
	for _, rows := range [][]Source{{a, b}, {b, a}} {
		g := goal{Generation: 1, Progress: progress{0: 10}, Selected: []int{0}, Seconds: target}
		fold(&g, rows, Proof{}, time.Now())
		if g.Generation != 2 || g.met() {
			t.Fatal(g)
		}
	}
}

func TestGoalPaddedWhole(t *testing.T) {
	g := goal{Progress: progress{}, Generation: 1}
	now := time.Now()
	p := Proof{Lengths: map[int]int64{0: 5, 2: 4}, Total: 10}
	rows := []Source{{Index: -2, Size: 10, Done: true}}
	fold(&g, rows, p, now)
	g.Seconds = target
	fold(&g, rows, p, now.Add(time.Minute))
	if g.Generation != 1 || !g.met() || len(g.Selected) != 2 {
		t.Fatal(g)
	}
}

func TestGoalWholePendingAfterEarned(t *testing.T) {
	g := goal{Progress: progress{0: 5, 1: 5}, Generation: 1, Selected: []int{0, 1}, Seconds: target, Size: 10}
	p := Proof{Lengths: map[int]int64{0: 5, 1: 5}, Total: 10}
	fold(&g, []Source{{Index: -2, Size: 10}}, p, time.Now())
	if !g.met() {
		t.Fatal(g)
	}
}

func TestGoalDeniedWithoutTrustedDenominator(t *testing.T) {
	g := goal{Progress: progress{}, Generation: 1, Uploaded: 9999}
	fold(&g, []Source{{Index: 0, Bytes: 1, Done: true}}, Proof{}, time.Now())
	if g.met() || g.remaining() != nil {
		t.Fatal(g)
	}
}

func TestGoalPendingClock(t *testing.T) {
	now := time.Now()
	g := goal{Progress: progress{0: 10}, Selected: []int{0}, Growth: new(now.Add(-24 * time.Hour)), Seconds: target}
	rows := []Source{{Index: 0, Size: 10, Done: true}, {Index: 1, Size: 50}}
	for _, at := range []time.Time{now, now.Add(time.Minute)} {
		fold(&g, rows, Proof{}, at)
		g.state(rows, false, at)
	}
	if g.Stopped == nil || !g.Stopped.Equal(now) {
		t.Fatal(g.Stopped)
	}
}
