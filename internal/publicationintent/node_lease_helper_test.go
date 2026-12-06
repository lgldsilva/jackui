package publicationintent

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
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

// nodeLeaseForIntent is nodeLeaseOf for the intent's own source node.
func nodeLeaseForIntent(t *testing.T, db *sql.DB, intentID string) nodelease.Lease {
	t.Helper()
	var node string
	if err := db.QueryRowContext(context.Background(), `SELECT source_node_id FROM publication_intents WHERE id=$1`, intentID).Scan(&node); err != nil {
		t.Fatalf("source node of %q: %v", intentID, err)
	}
	return nodeLeaseOf(t, db, node)
}

// nodeLeaseEnv / nodeLeaseFromEnv hand the parent's node lease to subprocess
// children: concurrent children acting as the same node must share ONE live
// lease (a second Acquire is ErrNodeBusy by design).
func nodeLeaseEnv(l nodelease.Lease) []string {
	return []string{"PUBLICATION_NODE_ID=" + l.NodeID, "PUBLICATION_NODE_INSTANCE=" + l.InstanceID, "PUBLICATION_NODE_EPOCH=" + strconv.FormatInt(l.Epoch, 10)}
}

func nodeLeaseFromEnv(t *testing.T) nodelease.Lease {
	t.Helper()
	epoch, err := strconv.ParseInt(os.Getenv("PUBLICATION_NODE_EPOCH"), 10, 64)
	if err != nil {
		t.Fatalf("node epoch from env: %v", err)
	}
	return nodelease.Lease{NodeID: os.Getenv("PUBLICATION_NODE_ID"), InstanceID: os.Getenv("PUBLICATION_NODE_INSTANCE"), Epoch: epoch}
}
