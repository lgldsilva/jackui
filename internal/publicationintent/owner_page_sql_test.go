package publicationintent

import (
	"regexp"
	"strings"
	"testing"
)

// The S2077 fix turned qIntentsByOwnerPaged into one raw literal with the
// columns spelled out instead of concatenating intentColumns. That trades a
// dynamic-looking query for a duplication risk, so this test IS the
// synchronization: it extracts the SELECT list from the literal and fails the
// moment it stops matching intentColumns — a column added to the shared
// constant without updating the page query (or vice versa) breaks here, not
// as a lost field on the manager's drive rows at runtime.
func TestQIntentsByOwnerPaged_ColumnsMatchIntentColumns(t *testing.T) {
	const from = " FROM publication_intents"
	i := strings.Index(qIntentsByOwnerPaged, from)
	if i < 0 {
		t.Fatalf("query lost its %q anchor: %q", from, qIntentsByOwnerPaged)
	}
	if !strings.HasPrefix(qIntentsByOwnerPaged, "SELECT ") {
		t.Fatalf("query must start with SELECT: %q", qIntentsByOwnerPaged)
	}
	inQuery := normalizeSQLColumns(qIntentsByOwnerPaged[len("SELECT "):i])
	inConst := normalizeSQLColumns(intentColumns)
	if inQuery != inConst {
		t.Fatalf("qIntentsByOwnerPaged columns drifted from intentColumns:\nquery:  %s\nintent: %s", inQuery, inConst)
	}
}

// The positional bind parameters the scan order depends on must survive the
// literal rewrite: $1 owner, $2 afterID, $3 limit — in that order, and $3 is
// the LIMIT.
func TestQIntentsByOwnerPaged_PositionalBindingsKept(t *testing.T) {
	for _, want := range []string{
		"owner_id=$1",
		"id > $2",
		"ORDER BY id LIMIT $3",
	} {
		if !strings.Contains(qIntentsByOwnerPaged, want) {
			t.Errorf("query lost %q:\n%s", want, qIntentsByOwnerPaged)
		}
	}
}

// normalizeSQLColumns collapses whitespace so the literal's line wrapping can
// differ from the constant's while the column list stays identical.
func normalizeSQLColumns(list string) string {
	return strings.TrimSpace(regexp.MustCompile(`\s+`).ReplaceAllString(strings.TrimSpace(list), " "))
}
