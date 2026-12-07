package publicationintent

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// The fence lives in the database: raw SQL that writes an intent lease
// without a live lease of the SOURCE node is refused too.
func TestPostgresIntentNodeFenceRefusesRawSQL(t *testing.T) {
	s := newDoorSetup(t, false)
	ctx := context.Background()
	other := nodeLeaseOf(t, s.db, "node-other")
	for _, tc := range []struct {
		name, query string
		args        []any
	}{
		{"forged instance", `UPDATE publication_intents SET lease_node_instance='forged' WHERE id=$1`, nil},
		{"future epoch", `UPDATE publication_intents SET lease_node_epoch=lease_node_epoch+1 WHERE id=$1`, nil},
		{"another node's live lease", `UPDATE publication_intents SET lease_node_instance=$2, lease_node_epoch=$3 WHERE id=$1`, []any{other.InstanceID, other.Epoch}},
	} {
		_, err := s.db.ExecContext(ctx, tc.query, append([]any{s.in.ID}, tc.args...)...)
		if code := pgCode(err); code != nodeFenceSQLState {
			t.Fatalf("%s: err=%v (SQLSTATE %q), want the node fence", tc.name, err, code)
		}
	}
}

// After a takeover, neither the old instance's untouched lease nor the NEW
// instance paired with the old (stale) epoch passes the fence.
func TestPostgresIntentNodeFenceRefusesRawSQLAfterTakeover(t *testing.T) {
	s := newDoorSetup(t, false)
	ctx := context.Background()
	next := takeOverNode(t, s.db, nodeLeaseOf(t, s.db, s.in.SourceNodeID))
	for _, tc := range []struct {
		name, query string
		args        []any
	}{
		{"keep the old lease", `UPDATE publication_intents SET revision=revision+1 WHERE id=$1`, nil},
		{"new instance, stale epoch", `UPDATE publication_intents SET lease_node_instance=$2, lease_node_epoch=$3 WHERE id=$1`, []any{next.InstanceID, next.Epoch - 1}},
	} {
		_, err := s.db.ExecContext(ctx, tc.query, append([]any{s.in.ID}, tc.args...)...)
		if code := pgCode(err); code != nodeFenceSQLState {
			t.Fatalf("%s: err=%v (SQLSTATE %q), want the node fence", tc.name, err, code)
		}
	}
}

// INSERT is fenced too: a row cannot be born leased to a forged instance.
func TestPostgresIntentNodeFenceRefusesALeasedInsert(t *testing.T) {
	s := newDoorSetup(t, false)
	_, err := s.db.ExecContext(context.Background(), `INSERT INTO publication_intents
	 (id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	  content_size,content_digest_algorithm,content_digest,state,revision,fencing_token,lease_owner,lease_expires_at,
	  lease_node_instance,lease_node_epoch)
	 VALUES ('intent-born-leased','key-born-leased',0,$1,'/staging/x','asset','v1','dest','acct',
	  1,'sha256',repeat('a',64),'staged',1,1,'worker-born',clock_timestamp()+interval '1 hour','forged',1)`, s.in.SourceNodeID)
	if code := pgCode(err); code != nodeFenceSQLState {
		t.Fatalf("INSERT born leased to a forged instance: err=%v (SQLSTATE %q), want the node fence", err, code)
	}
}

// The CHECK is the backstop for an owner who disables the fence trigger: a
// lease without node columns is still refused (BEFORE triggers run first, so
// only with the fence off is the CHECK the refusing door).
func TestPostgresIntentLeaseWithoutNodeIsRefusedWithTheFenceOff(t *testing.T) {
	s := newDoorSetup(t, false)
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `ALTER TABLE publication_intents DISABLE TRIGGER trg_publication_intents_node_fence`); err != nil {
		t.Fatal(err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE publication_intents SET lease_node_instance=NULL, lease_node_epoch=NULL WHERE id=$1`, s.in.ID)
	if code := pgCode(err); code != "23514" {
		t.Fatalf("lease without node columns, fence off: err=%v (SQLSTATE %q), want the CHECK (23514)", err, code)
	}
}

// Moving the intent to another node is refused on its own, even with no lease
// to fence: that node's lease would otherwise pass for bytes it does not hold.
func TestPostgresIntentSourceNodeIsImmutable(t *testing.T) {
	s := newDoorSetup(t, false)
	ctx := context.Background()
	if err := s.store.Release(ctx, s.lease); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE publication_intents SET source_node_id='node-other' WHERE id=$1`, s.in.ID); pgCode(err) != "P0001" {
		t.Fatalf("moving the source node err=%v, want the immutability trigger (P0001)", err)
	}
}
