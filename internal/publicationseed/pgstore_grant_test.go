package publicationseed

import (
	"context"
	"database/sql"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func execAll(t *testing.T, db *sql.DB, queries ...string) {
	t.Helper()
	for _, q := range queries {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// grantLib gives user 5 (already created) the "lib" destination.
func grantLib(t *testing.T, db *sql.DB) {
	t.Helper()
	execAll(t, db, `INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES (5, 'acct', 'lib')`)
}

// Candidates and links say whether the owner still holds the destination
// grant: a grant row, on an active account that may publish. A disabled
// destination does not count against a linked seed.
func TestPGIntentsReportTheDestinationGrant(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	s, err := NewPGIntents(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertDestination(t, db, "lib", "/mnt/gdrive/jackui", true)
	execAll(t, db,
		`INSERT INTO users (id, username, password_hash, role, status) VALUES (5, 'owner', 'x', 'user', 'active')`,
		`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES (5, 'acct', 'lib')`)
	insertIntent(t, db, "waiting", "swarm/"+testHash+"/0", "remote_verified", "lib", true)
	insertIntent(t, db, "linked", "swarm/"+testHash+"/1", "remote_verified", "lib", true)
	if ok, err := s.Link(ctx, "linked", 7); err != nil || !ok {
		t.Fatalf("link = %t, %v", ok, err)
	}

	steps := []struct {
		name, query string
		noGrant     bool
	}{
		{"granted", `SELECT 1`, false},
		{"guest", `UPDATE users SET role = 'guest' WHERE id = 5`, true},
		{"disabled account", `UPDATE users SET role = 'user', status = 'disabled' WHERE id = 5`, true},
		{"restored", `UPDATE users SET status = 'active' WHERE id = 5`, false},
		{"destination disabled", `UPDATE publication_drive_destinations SET enabled = false`, false},
		{"grant removed", `DELETE FROM publication_drive_grants`, true},
	}
	for _, step := range steps {
		execAll(t, db, step.query)
		links, err := s.Linked(ctx)
		if err != nil || len(links) != 1 || links[0].NoGrant != step.noGrant {
			t.Fatalf("%s: links = %+v, %v, want noGrant=%t", step.name, links, err, step.noGrant)
		}
		pending, err := s.Pending(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 1 && pending[0].NoGrant != step.noGrant {
			t.Fatalf("%s: candidate = %+v, want noGrant=%t", step.name, pending[0], step.noGrant)
		}
	}
}
