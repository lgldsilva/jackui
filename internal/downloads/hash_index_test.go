package downloads

import (
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// plan returns how PostgreSQL runs query on a table where one owner has 20,000
// rows in packs of 100 files, half of them of an older release.
func plan(t *testing.T, query string, args ...any) string {
	t.Helper()
	pool := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, pool, 1, 2)
	s, err := New(pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO downloads (user_id, info_hash, file_index, file_path, file_size, name, magnet, tracker, category, status)
			SELECT 1, CASE WHEN n%200 < 100 THEN upper(md5((n/100)::text)) ELSE md5((n/100)::text) END, n%100, '', 0, 'n', 'm', '', '', 'queued'
			FROM generate_series(0, 19999) n`,
		`ANALYZE downloads`,
	} {
		if _, err := pool.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.db.QueryContext(t.Context(), "EXPLAIN "+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

const hashOfPack7 = "8f14e45fceea167a5a36dedd4bea2543" // md5('7')

func wantHashIndex(t *testing.T, query string, args ...any) {
	t.Helper()
	if got := plan(t, query, args...); !strings.Contains(got, "idx_dl_lower_hash") || strings.Contains(got, "Seq Scan on downloads") {
		t.Errorf("plan:\n%s", got)
	}
}

func TestLookupByKeyUsesTheHashIndex(t *testing.T) {
	wantHashIndex(t, sqlByKey, 1, hashOfPack7, 5)
}

func TestEffectiveLimitsUseTheHashIndex(t *testing.T) {
	wantHashIndex(t, sqlEffectiveLimits, hashOfPack7, hashOfPack7)
}
