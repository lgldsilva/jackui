package publicationseed

import (
	"context"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// A subquery per linked file is priced per file: with thousands of
// files the estimate alone made PostgreSQL JIT-compile the query at every tick
// (24,550 files on a 0.5 CPU server: 11.7 s, against 0.2 s without it).
func TestLinkedRunsNoSubqueryPerFile(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	rows, err := db.QueryContext(t.Context(), `EXPLAIN `+qLinked)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.String(), "SubPlan") {
		t.Errorf("plan of qLinked\n%s", plan.String())
	}
}

// Other users' grants, and the owner's on other destinations, neither count nor
// repeat a link.
func TestLinkedListsEachIntentOnce(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 5, 6)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	insertDestination(t, db, "lib", "/mnt/a", true)
	insertDestination(t, db, "other", "/mnt/b", true)
	execAll(t, db, `INSERT INTO publication_drive_grants (user_id, account_id, logical_id)
	 VALUES (5, 'acct', 'lib'), (6, 'acct', 'lib'), (6, 'acct', 'other')`)
	insertIntent(t, db, "granted", "swarm/"+testHash+"/0", "remote_verified", "lib", true)
	insertIntent(t, db, "ungranted", "swarm/"+testHash+"/1", "remote_verified", "other", true)
	for i, id := range []string{"granted", "ungranted"} {
		if ok, err := s.Link(context.Background(), id, int64(i+1)); err != nil || !ok {
			t.Fatalf("link %s = %t, %v", id, ok, err)
		}
	}
	links, err := s.Linked(context.Background())
	if err != nil || len(links) != 2 {
		t.Fatalf("links = %+v, %v, want each intent once", links, err)
	}
	for _, l := range links {
		if l.NoGrant != (l.IntentID == "ungranted") {
			t.Errorf("%s: noGrant = %t", l.IntentID, l.NoGrant)
		}
	}
}
