package seedgoal

import (
	"math"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestGoalRules(t *testing.T) {
	for _, tc := range []struct {
		n, total int64
		want     int
	}{{10, 100, 0}, {11, 100, 2}, {1, 0, 1}, {0, 0, 0}, {math.MaxInt64, math.MaxInt64, 2}} {
		if partial(tc.n, tc.total) != tc.want {
			t.Fatal(tc)
		}
	}
	for _, tc := range []struct {
		n, d int64
		want float64
	}{{105, 100, 0}, {104, 100, .01}, {1, 3, .72}, {math.MaxInt64, math.MaxInt64, .05}} {
		if ratio(tc.n, tc.d) != tc.want {
			t.Fatal(tc)
		}
	}
	for _, host := range []string{"amigos-share.club.evil", "notamigos-share.club", "amigos-share.club@evil"} {
		if Amigos("https://" + host + "/") {
			t.Fatal(host)
		}
	}
	if !Amigos("udp://x.Amigos-share.club:90/") {
		t.Fatal("subdomain")
	}
}

func TestGoalMaxima(t *testing.T) {
	p := progress{}
	for _, i := range []int{4, 0, 0, 4, -2} {
		p.add(i, 8, 6)
	}
	if p.unique() != 12 {
		t.Fatal(p)
	}
	p.add(-2, 15, 20)
	p.add(0, 2, 6)
	q, err := decode(p.pack())
	if err != nil || q.unique() != 15 || q[0] != 6 {
		t.Fatal(q, err)
	}
	if _, err = decode([]byte{1, 2}); err == nil {
		t.Fatal("corrupt")
	}
}

func TestGoalInterval(t *testing.T) {
	now := time.Now()
	b := sample{at: now, handle: 1, generation: 1, uploaded: 100}
	for _, tc := range []struct {
		s           int
		id, gen     int
		up          int64
		overlap, ok bool
	}{{60, 1, 1, 120, false, true}, {120, 1, 1, 120, false, true}, {121, 1, 1, 120, false, false}, {60, 2, 1, 120, false, false}, {60, 1, 2, 120, false, false}, {60, 1, 1, 99, false, false}, {60, 1, 1, 120, true, false}} {
		g := goal{Seconds: 273540, Eligible: 2}
		if tc.overlap {
			g.Until = new(now.Add(time.Second))
		}
		g.credit(b, sample{at: now.Add(time.Duration(tc.s) * time.Second), handle: tc.id, generation: int64(tc.gen), uploaded: tc.up})
		if g.met() != tc.ok || (g.Uploaded == 20) != tc.ok {
			t.Fatal(tc, g)
		}
	}
}

func TestGoalMigration(t *testing.T) {
	db := dbtest.NewDB(t)
	dbtest.SeedUsers(t, db, 1)
	if _, err := db.Exec("INSERT INTO seed_goals(user_id,info_hash) VALUES(1,repeat('a',40))"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE seed_goals SET warned=3"); err == nil {
		t.Fatal("invalid warning")
	}
}

func TestGoalNoCreditAcrossSelectionChange(t *testing.T) {
	now := time.Now()
	g := goal{}
	g.credit(sample{at: now, handle: 1, selected: []int{1}}, sample{at: now.Add(time.Minute), handle: 1, selected: []int{2}, uploaded: 90})
	if g.Seconds != 0 || g.Uploaded != 0 {
		t.Fatal(g)
	}
}

func TestGoalUnchangedProgress(t *testing.T) {
	g := goal{Generation: 1, Progress: progress{0: 4}}
	g.packed = g.Progress.pack()
	before := &g.packed[0]
	fold(&g, []Source{{Index: 0, Bytes: 3, Size: 10}}, Proof{}, time.Now())
	if &g.blob()[0] != before {
		t.Fatal("repacked regression")
	}
	fold(&g, []Source{{Index: 0, Bytes: 7, Size: 10}}, Proof{}, time.Now())
	got, err := decode(g.blob())
	if err != nil || got[0] != 7 {
		t.Fatal(err, got)
	}
}
