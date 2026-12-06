package publicationstream

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

var (
	nodeLeasesMu sync.Mutex
	nodeLeases   = map[string]nodelease.Lease{}
)

// nodeLeaseOf returns a live lease of nodeID in db, acquired once per
// (database, node) and released when the test ends: tests that are not about
// node ownership act as the intent's own source node.
func nodeLeaseOf(t *testing.T, db *sql.DB, nodeID string) nodelease.Lease {
	t.Helper()
	key := fmt.Sprintf("%p/%s", db, nodeID)
	nodeLeasesMu.Lock()
	defer nodeLeasesMu.Unlock()
	if l, ok := nodeLeases[key]; ok {
		return l
	}
	nodes, err := nodelease.New(db)
	if err != nil {
		t.Fatal(err)
	}
	l, err := nodes.Acquire(context.Background(), nodeID, 10*time.Minute)
	if err != nil {
		t.Fatalf("acquire node lease %q: %v", nodeID, err)
	}
	nodeLeases[key] = l
	t.Cleanup(func() {
		nodeLeasesMu.Lock()
		delete(nodeLeases, key)
		nodeLeasesMu.Unlock()
		// Free the identity for the next (sub)test on the same database; a
		// test that already lost or released it gets ErrLeaseLost, ignored.
		_ = nodes.Release(context.Background(), l)
	})
	return l
}
