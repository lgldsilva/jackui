package db_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/db"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

// Smoke test: dbtest.NewDB must hand back a pool whose private schema already
// ran the migrations (the unaccent extension is reachable), proving Open +
// Migrate + schema isolation work against a real Postgres.
func TestMigrateAndExtension(t *testing.T) {
	pool := dbtest.NewDB(t)

	var got string
	if err := pool.QueryRow(`SELECT unaccent('Pelé')`).Scan(&got); err != nil {
		t.Fatalf("unaccent: %v", err)
	}
	if got != "Pele" {
		t.Errorf("unaccent('Pelé') = %q, want %q", got, "Pele")
	}
}

// Open should surface an error (not hang) when the DSN points nowhere, within
// the backoff budget.
func TestOpenUnreachable(t *testing.T) {
	ctx := context.Background()
	_, err := db.Open(ctx, "postgres://nobody:nobody@127.0.0.1:1/none?sslmode=disable", 2*time.Second)
	if err == nil {
		t.Fatal("expected error for unreachable DSN")
	}
}

// TestMigration0016RoundTrip locks the 0016 down→up round trip: the down
// removes EXACTLY the objects 0016 created (origins table, evidence_mode
// column, both CHECKs, the immutability trigger and its function — no
// residue on publication_intents), and the up restores them.
func TestMigration0016RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t) // applies 0001–0016
	down, err := os.ReadFile("migrations/0016_publication_intent_origins.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0016_publication_intent_origins.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Down: drop everything 0016 created.
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0016: %v", err)
	}
	// Residue probe is scoped to this schema: regclass/tgrelid/conrelid
	// resolve through search_path, so other schemas' same-named objects
	// cannot produce false matches.
	const afterDown = `SELECT
	 to_regclass('publication_intent_origins') IS NOT NULL,
	 EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid='publication_intents'::regclass AND attname='evidence_mode' AND NOT attisdropped),
	 EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_intents'::regclass AND conname IN ('publication_intents_evidence_mode_check','publication_intents_pieces_mode_open_check')),
	 EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='publication_intents'::regclass AND tgname='trg_publication_intents_evidence_mode_immutable' AND NOT tgisinternal),
	 EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname='publication_intents_evidence_mode_immutable' AND n.nspname = current_schema())`
	var origins, column, checks, trigger, fn bool
	if err := pool.QueryRowContext(ctx, afterDown).Scan(&origins, &column, &checks, &trigger, &fn); err != nil {
		t.Fatal(err)
	}
	if origins || column || checks || trigger || fn {
		t.Fatalf("down 0016 left residue: origins=%t column=%t checks=%t trigger=%t function=%t", origins, column, checks, trigger, fn)
	}

	// Up: every object comes back.
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0016 again: %v", err)
	}
	if err := pool.QueryRowContext(ctx, afterDown).Scan(&origins, &column, &checks, &trigger, &fn); err != nil {
		t.Fatal(err)
	}
	if !origins || !column || !checks || !trigger || !fn {
		t.Fatalf("up 0016 did not restore its objects: origins=%t column=%t checks=%t trigger=%t function=%t", origins, column, checks, trigger, fn)
	}
}

// TestMigration0017RoundTrip locks the 0017 down→up round trip: the down
// removes EXACTLY the objects 0017 created (the four observed_* columns, the
// parity CHECK, both closing CHECKs, the pieces journal trigger and its
// function — no residue on publication_intents) and restores the 0016 guards
// (the legacy manifest closing rule plus pieces_mode_open_check); the up
// replaces them again with the mode-conditional close_check and the journal
// trigger, locating the legacy CHECK it must replace by definition and
// failing closed unless it finds it exactly once.
func TestMigration0017RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t) // applies every embedded migration (0017 is not the last)
	down, err := os.ReadFile("migrations/0017_publication_observed_verification.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0017_publication_observed_verification.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Down: drop everything 0017 created, restore 0016's guards.
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0017: %v", err)
	}
	const afterDown = `SELECT
	 EXISTS (SELECT 1 FROM pg_attribute WHERE attrelid='publication_intents'::regclass AND attname IN ('observed_digest_algorithm','observed_digest','observed_drive_revision_id','observed_at') AND NOT attisdropped),
	 EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_intents'::regclass AND conname IN ('publication_intents_observed_evidence_check','publication_intents_close_check')),
	 NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_intents'::regclass AND conname IN ('publication_intents_manifest_close_check','publication_intents_pieces_mode_open_check')),
	 NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='publication_intents'::regclass AND tgname='trg_publication_intents_pieces_verified_journal' AND NOT tgisinternal),
	 NOT EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname='publication_intents_pieces_verified_journal' AND n.nspname = current_schema()),
	 EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_visibility'::regclass AND contype='c' AND pg_get_constraintdef(oid) LIKE '%evidence_method = %exact_version_full_read%'),
	 NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_visibility'::regclass AND contype='c' AND pg_get_constraintdef(oid) LIKE '%observed_sha256_full_read_v1%'),
	 NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='publication_visibility'::regclass AND tgname='trg_publication_visibility_mode_method' AND NOT tgisinternal),
	 NOT EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname='publication_visibility_mode_method' AND n.nspname = current_schema())`
	var columns, checks, restoredMissing, triggerGone, functionGone, visOriginalCheck, visWidenedGone, visTriggerGone, visFunctionGone bool
	if err := pool.QueryRowContext(ctx, afterDown).Scan(&columns, &checks, &restoredMissing, &triggerGone, &functionGone, &visOriginalCheck, &visWidenedGone, &visTriggerGone, &visFunctionGone); err != nil {
		t.Fatal(err)
	}
	// columns/checks must be GONE (probe answers EXISTS), the 0016 guards
	// must be BACK (probe answers NOT EXISTS), and trigger/function GONE —
	// on publication_intents AND on publication_visibility: the down restores
	// the 0012 original visibility CHECK (exact_version_full_read only) and
	// removes the mode-method trigger/function 0017 added.
	if columns || checks || restoredMissing || !triggerGone || !functionGone || !visOriginalCheck || !visWidenedGone || !visTriggerGone || !visFunctionGone {
		t.Fatalf("down 0017 wrong: columns=%t checks=%t restored0016=%t trigger=%t function=%t "+
			"visibility(origCheck=%t widenedGone=%t triggerGone=%t functionGone=%t)",
			columns, checks, !restoredMissing, !triggerGone, !functionGone, visOriginalCheck, visWidenedGone, visTriggerGone, visFunctionGone)
	}

	// Up: the DO block replaces the restored legacy CHECK by definition and
	// every object comes back.
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0017 again: %v", err)
	}
	const afterUp = `SELECT
	 (SELECT count(*) FROM pg_attribute WHERE attrelid='publication_intents'::regclass AND attname IN ('observed_digest_algorithm','observed_digest','observed_drive_revision_id','observed_at') AND NOT attisdropped) = 4,
	 EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_intents'::regclass AND conname IN ('publication_intents_observed_evidence_check','publication_intents_close_check')),
	 NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_intents'::regclass AND conname IN ('publication_intents_manifest_close_check','publication_intents_pieces_mode_open_check')),
	 EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='publication_intents'::regclass AND tgname='trg_publication_intents_pieces_verified_journal' AND NOT tgisinternal),
	 EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname='publication_intents_pieces_verified_journal' AND n.nspname = current_schema()),
	 EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='publication_visibility'::regclass AND contype='c' AND pg_get_constraintdef(oid) LIKE '%observed_sha256_full_read_v1%'),
	 EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid='publication_visibility'::regclass AND tgname='trg_publication_visibility_mode_method' AND NOT tgisinternal),
	 EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname='publication_visibility_mode_method' AND n.nspname = current_schema())`
	var columnsUp, checksUp, legacyGone, triggerUp, fnUp, visWidened, visTrigger, visFn bool
	if err := pool.QueryRowContext(ctx, afterUp).Scan(&columnsUp, &checksUp, &legacyGone, &triggerUp, &fnUp, &visWidened, &visTrigger, &visFn); err != nil {
		t.Fatal(err)
	}
	if !columnsUp || !checksUp || !legacyGone || !triggerUp || !fnUp || !visWidened || !visTrigger || !visFn {
		t.Fatalf("up 0017 did not restore its objects: columns=%t checks=%t legacyGone=%t trigger=%t function=%t "+
			"visibility(widened=%t trigger=%t function=%t)",
			columnsUp, checksUp, legacyGone, triggerUp, fnUp, visWidened, visTrigger, visFn)
	}
}

// TestMigration0018RoundTrip: 0018 is additive and isolated (node_instances
// plus its guards); down removes exactly those objects and up restores
// them.
func TestMigration0018RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0018_node_instances.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0018_node_instances.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// The triggers die with the table; the functions must be dropped
	// explicitly, so the probe counts both guard functions and, while the
	// table exists, all three triggers.
	const probe = `SELECT
	 to_regclass('node_instances') IS NOT NULL,
	 (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname IN ('node_instances_epoch_guard', 'node_instances_no_delete') AND n.nspname = current_schema()),
	 (SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
	  JOIN pg_namespace tn ON tn.oid = c.relnamespace
	  WHERE NOT tg.tgisinternal AND tn.nspname = current_schema()
	  AND tg.tgname IN ('trg_node_instances_epoch_guard', 'trg_node_instances_no_delete', 'trg_node_instances_no_truncate')
	  AND tgrelid = COALESCE(to_regclass('node_instances'), 0))`
	check := func(stage string, wantTable, wantGuards bool) {
		t.Helper()
		var table bool
		var fns, trgs int
		if err := pool.QueryRowContext(ctx, probe).Scan(&table, &fns, &trgs); err != nil {
			t.Fatal(err)
		}
		wantFns, wantTrgs := 0, 0
		if wantGuards {
			wantFns, wantTrgs = 2, 3
		}
		if table != wantTable || fns != wantFns || trgs != wantTrgs {
			t.Fatalf("%s: table=%t functions=%d triggers=%d, want table=%t functions=%d triggers=%d", stage, table, fns, trgs, wantTable, wantFns, wantTrgs)
		}
	}
	check("after migrate", true, true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0018: %v", err)
	}
	check("after down", false, false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0018 again: %v", err)
	}
	check("after up", true, true)
}

// 0019 adds the node-fence columns, CHECK, immutability and fence triggers to
// publication_intents; down removes all of them, and up clears any intent
// lease taken without a node (a pre-0019 holder must re-claim).
func TestMigration0019RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0019_publication_intent_node_fence.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0019_publication_intent_node_fence.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const probe = `SELECT
	 (SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema()
	  AND table_name = 'publication_intents' AND column_name IN ('lease_node_instance', 'lease_node_epoch')),
	 (SELECT count(*) FROM pg_constraint WHERE conname IN ('publication_intents_lease_node_chk', 'publication_intents_source_node_id_chk')
	  AND conrelid = to_regclass('publication_intents')),
	 (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname IN ('publication_intents_node_fence', 'publication_intents_source_node_immutable', 'node_lease_assert_live') AND n.nspname = current_schema()),
	 (SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
	  JOIN pg_namespace tn ON tn.oid = c.relnamespace
	  WHERE NOT tg.tgisinternal AND tn.nspname = current_schema()
	  AND tg.tgname IN ('trg_publication_intents_node_fence', 'trg_publication_intents_source_node_immutable')
	  AND tgrelid = to_regclass('publication_intents'))`
	check := func(stage string, want int) {
		t.Helper()
		var cols, chk, fns, trgs int
		if err := pool.QueryRowContext(ctx, probe).Scan(&cols, &chk, &fns, &trgs); err != nil {
			t.Fatal(err)
		}
		if cols != 2*want || chk != 2*want || fns != 3*want || trgs != 2*want {
			t.Fatalf("%s: columns=%d checks=%d functions=%d triggers=%d, want %d of each", stage, cols, chk, fns, trgs, 2*want)
		}
	}
	check("after migrate", 1)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0019: %v", err)
	}
	check("after down", 0)
	// A lease written the pre-0019 way (no node) must not survive the up.
	if _, err := pool.ExecContext(ctx, `INSERT INTO publication_intents
	 (id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	  content_size,content_digest_algorithm,content_digest,state,revision,fencing_token,lease_owner,lease_expires_at)
	 VALUES ('intent-pre-0019','key-pre-0019',0,'node-a','/staging/a','asset','v1','dest','acct',
	  1,'sha256',repeat('a',64),'staged',1,1,'worker-pre-0019',clock_timestamp()+interval '1 hour')`); err != nil {
		t.Fatalf("seed pre-0019 lease: %v", err)
	}
	// A source node no node lease could hold stops the up (fail closed).
	if _, err := pool.ExecContext(ctx, `UPDATE publication_intents SET source_node_id='Host.lan' WHERE id='intent-pre-0019'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, string(up)); err == nil || !strings.Contains(err.Error(), "not a valid node id") {
		t.Fatalf("up 0019 over an invalid source node err=%v, want the fail-closed refusal", err)
	}
	check("after refused up", 0)
	if _, err := pool.ExecContext(ctx, `UPDATE publication_intents SET source_node_id='node-a' WHERE id='intent-pre-0019'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0019 again: %v", err)
	}
	check("after up", 1)
	var owner sql.NullString
	var revision int64
	if err := pool.QueryRowContext(ctx, `SELECT lease_owner, revision FROM publication_intents WHERE id='intent-pre-0019'`).Scan(&owner, &revision); err != nil {
		t.Fatal(err)
	}
	if owner.Valid || revision != 2 {
		t.Fatalf("pre-0019 lease after up: owner=%v revision=%d, want cleared at revision 2", owner, revision)
	}
}

// 0020 creates node_downloads with its guard functions and triggers; down
// removes all of them and leaves the legacy downloads table alone.
func TestMigration0020RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0020_node_downloads.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0020_node_downloads.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const probe = `SELECT
	 to_regclass('node_downloads') IS NOT NULL,
	 to_regclass('downloads') IS NOT NULL,
	 (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname IN ('node_downloads_ownership_guard', 'node_downloads_node_fence', 'node_downloads_no_delete_active', 'node_downloads_no_truncate_active')
	  AND n.nspname = current_schema()),
	 (SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
	  JOIN pg_namespace tn ON tn.oid = c.relnamespace
	  WHERE NOT tg.tgisinternal AND tn.nspname = current_schema()
	  AND tg.tgname IN ('trg_node_downloads_1_ownership_guard', 'trg_node_downloads_2_node_fence', 'trg_node_downloads_no_delete_active', 'trg_node_downloads_no_truncate_active')
	  AND tgrelid = COALESCE(to_regclass('node_downloads'), 0))`
	check := func(stage string, want bool) {
		t.Helper()
		var table, legacy bool
		var fns, trgs int
		if err := pool.QueryRowContext(ctx, probe).Scan(&table, &legacy, &fns, &trgs); err != nil {
			t.Fatal(err)
		}
		n := 0
		if want {
			n = 4
		}
		if table != want || !legacy || fns != n || trgs != n {
			t.Fatalf("%s: table=%t legacy=%t functions=%d triggers=%d, want table=%t legacy=true %d/%d", stage, table, legacy, fns, trgs, want, n, n)
		}
	}
	check("after migrate", true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0020: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0020 again: %v", err)
	}
	check("after up", true)
}

func TestMigration0021RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0021_publication_source_binding.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0021_publication_source_binding.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const probe = `SELECT
	 (SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	  WHERE p.proname IN ('publication_intent_origin_binding_guard', 'publication_intent_origin_immutable', 'publication_intents_source_tuple_immutable')
	  AND n.nspname = current_schema()),
	 (SELECT count(*) FROM pg_trigger tg JOIN pg_class c ON c.oid = tg.tgrelid
	  JOIN pg_namespace tn ON tn.oid = c.relnamespace
	  WHERE NOT tg.tgisinternal AND tn.nspname = current_schema()
	  AND tg.tgname IN ('trg_publication_intent_origin_binding', 'trg_publication_intent_origin_immutable', 'trg_publication_intents_source_tuple_immutable'))`
	check := func(stage string, want int) {
		t.Helper()
		var fns, trgs int
		if err := pool.QueryRowContext(ctx, probe).Scan(&fns, &trgs); err != nil {
			t.Fatal(err)
		}
		if fns != want || trgs != want {
			t.Fatalf("%s: functions=%d triggers=%d, want %d/%d", stage, fns, trgs, want, want)
		}
	}
	check("after migrate", 3)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0021: %v", err)
	}
	check("after down", 0)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0021 again: %v", err)
	}
	check("after up", 3)
}

func TestMigration0022RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0022_publication_intents_node_queue.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0022_publication_intents_node_queue.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(stage string, want bool) {
		t.Helper()
		var present bool
		if err := pool.QueryRowContext(ctx, `SELECT to_regclass('idx_publication_intents_node_queue') IS NOT NULL`).Scan(&present); err != nil {
			t.Fatal(err)
		}
		if present != want {
			t.Fatalf("%s: index present=%t, want %t", stage, present, want)
		}
	}
	check("after migrate", true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0022: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0022 again: %v", err)
	}
	check("after up", true)
}

func TestMigration0023RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0023_publication_drive_unproven_head.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0023_publication_drive_unproven_head.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(stage string, want bool) {
		t.Helper()
		var present bool
		if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'publication_drive_uploads' AND column_name = 'unproven_head_id')`).Scan(&present); err != nil {
			t.Fatal(err)
		}
		if present != want {
			t.Fatalf("%s: column present=%t, want %t", stage, present, want)
		}
	}
	check("after migrate", true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0023: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0023 again: %v", err)
	}
	check("after up", true)
}

func TestMigration0024RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0024_publication_drive_destinations.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0024_publication_drive_destinations.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(stage string, want bool) {
		t.Helper()
		var present bool
		if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables
		 WHERE table_schema = current_schema() AND table_name = 'publication_drive_destinations')`).Scan(&present); err != nil {
			t.Fatal(err)
		}
		if present != want {
			t.Fatalf("%s: table present=%t, want %t", stage, present, want)
		}
	}
	// 0025's grants reference this table: migrate down in order, as
	// golang-migrate does, and back up.
	grantsDown, err := os.ReadFile("migrations/0025_publication_drive_grants.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	grantsUp, err := os.ReadFile("migrations/0025_publication_drive_grants.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	check("after migrate", true)
	if _, err := pool.ExecContext(ctx, string(grantsDown)); err != nil {
		t.Fatalf("down 0025: %v", err)
	}
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0024: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0024 again: %v", err)
	}
	if _, err := pool.ExecContext(ctx, string(grantsUp)); err != nil {
		t.Fatalf("up 0025 again: %v", err)
	}
	check("after up", true)
}

func TestMigration0025RoundTrip(t *testing.T) {
	pool := dbtest.NewIsolatedDB(t)
	down, err := os.ReadFile("migrations/0025_publication_drive_grants.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := os.ReadFile("migrations/0025_publication_drive_grants.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	check := func(stage string, want bool) {
		t.Helper()
		var present bool
		if err := pool.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables
		 WHERE table_schema = current_schema() AND table_name = 'publication_drive_grants')`).Scan(&present); err != nil {
			t.Fatal(err)
		}
		if present != want {
			t.Fatalf("%s: table present=%t, want %t", stage, present, want)
		}
	}
	check("after migrate", true)
	if _, err := pool.ExecContext(ctx, string(down)); err != nil {
		t.Fatalf("down 0025: %v", err)
	}
	check("after down", false)
	if _, err := pool.ExecContext(ctx, string(up)); err != nil {
		t.Fatalf("up 0025 again: %v", err)
	}
	check("after up", true)
}
