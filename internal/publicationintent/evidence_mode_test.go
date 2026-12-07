package publicationintent

// EVIDENCE MODE + ORIGIN PERSISTENCE (migration 0016) — the durable record of
// WHICH evidence a publication is held to (EvidenceManifestSHA256, the only
// mode before this slice, or EvidenceTorrentV1Pieces) and, for the observed
// mode, the OriginIdentity the approved metainfo admitted, persisted BEFORE
// any I/O in publication_intent_origins. The tests here prove:
//
//   - Create fails closed: an unknown, empty or contradictory mode/origin
//     pair never opens a transaction and never persists a row.
//   - Reading goes through scanIntent: the mode survives Get, Claim and the
//     leased transitions, and an unknown persisted mode is ErrInvalid, not a
//     silently degraded read.
//   - The mode never gates the transitions UP TO remote_created: a
//     torrent_v1_pieces intent walks staged → publishing → remote_created
//     exactly like a manifest one. The manifest verification rule, however,
//     must NOT close a pieces intent (ContentDigest there is the metainfo's
//     digest, an admission artifact): RecordVerification refuses the mode,
//     permanently — the pieces close is RecordObservedVerification's, from
//     the journaled digest plus a checked readback verdict.
//   - Migration 0016 is additive: legacy rows (written before the column
//     existed) read back as manifest_sha256, the only evidence they could
//     have been produced under.
import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// torrentFixture is a valid torrent_v1_pieces intent: owner > 0 (the
// observed-digest journal floor — admission refuses owner 0 in this mode),
// exactly one admitted origin.
func torrentFixture(id string) Intent {
	in := stagedFixture()
	in.OwnerID = 7
	in.ID = id
	in.IdempotencyKey = "torrent-key-" + id
	in.AssetID = "torrent-asset-" + id
	in.EvidenceMode = EvidenceTorrentV1Pieces
	in.Origin = &OriginIdentity{InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", FileIndex: 2, Offset: 4096, Length: in.ContentSize}
	return in
}

// Create must fail closed on every invalid mode/origin combination BEFORE any
// transaction: no intent row and no origin row may survive an invalid Create.
func TestPostgresCreateEvidenceModeFailsClosed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	cases := map[string]func(in Intent) Intent{
		"torrent owner 0":        func(in Intent) Intent { in.OwnerID = 0; return in },
		"unknown mode":           func(in Intent) Intent { in.EvidenceMode = "piece_count"; return in },
		"torrent without origin": func(in Intent) Intent { in.EvidenceMode = EvidenceTorrentV1Pieces; in.Origin = nil; return in },
		"manifest with origin": func(in Intent) Intent {
			in.EvidenceMode = EvidenceManifestSHA256
			in.Origin = &OriginIdentity{InfoHash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", FileIndex: 0, Offset: 0, Length: in.ContentSize}
			return in
		},
		"torrent zero length":     func(in Intent) Intent { in.Origin.Length = 0; return in },
		"torrent negative offset": func(in Intent) Intent { in.Origin.Offset = -1; return in },
		"torrent negative index":  func(in Intent) Intent { in.Origin.FileIndex = -1; return in },
		"torrent short infohash":  func(in Intent) Intent { in.Origin.InfoHash = "aaaa"; return in },
		"torrent uppercase hash":  func(in Intent) Intent { in.Origin.InfoHash = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"; return in },
		"mode wrong case":         func(in Intent) Intent { in.EvidenceMode = "MANIFEST_SHA256"; return in },
		// Execute refuses a non-SHA-256 pieces intent before the claim, so one
		// admitted would never be claimed nor failed: refused here instead.
		"torrent sha1 digest": func(in Intent) Intent {
			in.DigestAlgorithm, in.ContentDigest = "sha1", strings.Repeat("ab", 20)
			return in
		},
		"torrent md5 digest": func(in Intent) Intent {
			in.DigestAlgorithm, in.ContentDigest = "md5", strings.Repeat("ab", 16)
			return in
		},
		// The bytes published are the origin's: a declared size that differs
		// could never pass the size check of the readback.
		"torrent size differs from origin": func(in Intent) Intent { in.ContentSize = in.Origin.Length + 1; return in },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := mutate(torrentFixture("fail-closed-" + name))
			if _, err := store.Create(ctx, in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Create err=%v, want ErrInvalid", err)
			}
		})
	}
	var intents, origins int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_intents`).Scan(&intents); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_intent_origins`).Scan(&origins); err != nil {
		t.Fatal(err)
	}
	if intents != 0 || origins != 0 {
		t.Fatalf("invalid creates persisted rows: intents=%d origins=%d", intents, origins)
	}
}

// Migration 0016 is additive: a row written the way 0012 wrote it (no
// evidence_mode column in the INSERT) backfills as manifest_sha256 — the only
// evidence mode that existed — and reads back through the store as a manifest
// intent with no origin.
func TestPostgresLegacyIntentReadsBackAsManifestMode(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := stagedFixture()
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_intents
	 (id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,target_account_id,
	  content_size,content_digest_algorithm,content_digest,state,revision)
	 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,'staged',1)`,
		in.ID, in.IdempotencyKey, in.OwnerID, in.SourceNodeID, in.SourcePath, in.AssetID, in.AssetVersion,
		in.DestinationID, in.TargetAccountID, in.ContentSize, in.DigestAlgorithm, in.ContentDigest); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EvidenceMode != EvidenceManifestSHA256 || got.Origin != nil {
		t.Fatalf("legacy intent read back mode=%q origin=%+v, want manifest with no origin", got.EvidenceMode, got.Origin)
	}
}

// A manifest Create persists the mode and no origin row; a torrent Create
// persists the admitted origin exactly once and an identical duplicate Create
// (idempotency conflict) must not leave a second origin row behind.
func TestPostgresCreatePersistsModeAndOrigin(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	manifest := stagedFixture()
	created, err := store.Create(ctx, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if created.EvidenceMode != EvidenceManifestSHA256 || created.Origin != nil {
		t.Fatalf("manifest create=%+v", created)
	}
	// Empty EvidenceMode is the manifest default (the current behavior): it
	// never selects the observed mode.
	empty := stagedFixture()
	empty.ID = "empty-mode-default"
	empty.IdempotencyKey = "empty-mode-key"
	empty.AssetID = "empty-mode-asset"
	created, err = store.Create(ctx, empty)
	if err != nil {
		t.Fatal(err)
	}
	if created.EvidenceMode != EvidenceManifestSHA256 || created.Origin != nil {
		t.Fatalf("manifest create=%+v", created)
	}
	got, err := store.Get(ctx, manifest.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EvidenceMode != EvidenceManifestSHA256 || got.Origin != nil {
		t.Fatalf("manifest get=%+v", got)
	}

	torrent := torrentFixture("torrent-persist")
	created, err = store.Create(ctx, torrent)
	if err != nil {
		t.Fatal(err)
	}
	if created.EvidenceMode != EvidenceTorrentV1Pieces || created.Origin == nil || *created.Origin != *torrent.Origin {
		t.Fatalf("torrent create=%+v want origin %+v", created, *torrent.Origin)
	}
	got, err = store.Get(ctx, torrent.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.EvidenceMode != EvidenceTorrentV1Pieces || got.Origin == nil || *got.Origin != *torrent.Origin {
		t.Fatalf("torrent get=%+v want origin %+v", got, *torrent.Origin)
	}
	var origins int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_intent_origins WHERE intent_id=$1`, torrent.ID).Scan(&origins); err != nil {
		t.Fatal(err)
	}
	if origins != 1 {
		t.Fatalf("origin rows=%d, want exactly 1", origins)
	}
	if _, err := store.Create(ctx, torrent); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate create err=%v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_intent_origins WHERE intent_id=$1`, torrent.ID).Scan(&origins); err != nil {
		t.Fatal(err)
	}
	if origins != 1 {
		t.Fatalf("conflicting duplicate left origins=%d", origins)
	}
}

// The mode never gates a transition: a torrent_v1_pieces intent walks the
// exact same leased state machine — staged → publishing → remote_created →
// remote_verified — with the mode carried unchanged through every read.
func TestPostgresTorrentModeFollowsIdenticalStateTransitions(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in, err := store.Create(ctx, torrentFixture("torrent-flow"))
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Staged {
		t.Fatalf("initial state=%s", in.State)
	}
	claimed, err := store.Claim(ctx, in.ID, nodeLeaseForIntent(t, store.db, in.ID), "worker-torrent", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.State != Staged || claimed.EvidenceMode != EvidenceTorrentV1Pieces {
		t.Fatalf("claim=%+v", claimed)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	if started.State != Publishing || started.EvidenceMode != EvidenceTorrentV1Pieces {
		t.Fatalf("start=%+v", started)
	}
	remote, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{AccountID: in.TargetAccountID, ObjectID: "object", Version: "generation"})
	if err != nil {
		t.Fatal(err)
	}
	if remote.State != RemoteCreated || remote.EvidenceMode != EvidenceTorrentV1Pieces {
		t.Fatalf("remote=%+v", remote)
	}
	atRemoteCreated := leaseFor(t, remote)
	// The manifest rule cannot close a pieces intent: the digest it compares
	// (ContentDigest) is the METAINFO's digest in this mode, not the
	// published content's. The observed-evidence transition is a later
	// slice; until it exists this door is closed, fail closed.
	if _, err := store.RecordVerification(ctx, atRemoteCreated, Verification{Method: EvidenceExactVersionFullRead, Algorithm: in.DigestAlgorithm, Digest: in.ContentDigest}); !errors.Is(err, ErrVerificationBlocked) {
		t.Fatalf("verification of a pieces intent err=%v, want ErrVerificationBlocked", err)
	}
	got, err := store.Get(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteCreated || got.EvidenceMode != EvidenceTorrentV1Pieces || got.Origin == nil || *got.Origin != *in.Origin {
		t.Fatalf("get after refused verification=%+v", got)
	}
	if got.Revision != atRemoteCreated.Revision || got.Lease == nil || got.Lease.FencingToken != atRemoteCreated.FencingToken {
		t.Fatalf("refused verification mutated the intent: rev=%d lease=%+v want rev=%d", got.Revision, got.Lease, atRemoteCreated.Revision)
	}
	if got.Verification != nil {
		t.Fatalf("verification recorded on a pieces intent: %+v", got.Verification)
	}
	var method, algorithm, digest any
	if err := db.QueryRowContext(ctx, `SELECT verification_method, verification_algorithm, verification_digest FROM publication_intents WHERE id=$1`, in.ID).Scan(&method, &algorithm, &digest); err != nil {
		t.Fatal(err)
	}
	if method != nil || algorithm != nil || digest != nil {
		t.Fatalf("verification_* not null after refusal: %v %v %v", method, algorithm, digest)
	}
}

// A persisted unknown mode is a corrupt row: every read of it fails closed
// with ErrInvalid instead of silently degrading to another mode. The schema's
// own CHECK (0016) normally refuses to store such a mode, so the test drops
// that constraint on its private schema to exercise the repository's
// independent defense-in-depth read path (constraint dropped/migrated away,
// or a future mode a newer binary wrote before this one migrated).
func TestPostgresScanIntentFailsClosedOnUnknownPersistedMode(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, stagedFixture())
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a corrupt row written OUTSIDE the enforced schema: drop both
	// SQL guards (the mode CHECK and the immutability trigger — the trigger
	// alone already refuses the write) the way a schema owner would have to,
	// then write the bogus mode the repository must still refuse to read.
	if _, err := db.ExecContext(ctx, `ALTER TABLE publication_intents DROP CONSTRAINT publication_intents_evidence_mode_check`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DROP TRIGGER trg_publication_intents_evidence_mode_immutable ON publication_intents`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET evidence_mode='piece_count' WHERE id=$1`, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, created.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("corrupt mode err=%v, want ErrInvalid", err)
	}
}

// The schema itself enforces the same floor independently of the repository:
// invalid modes, invalid origins and foreign-owner origin bindings are
// rejected by SQL, not only by Create.
func TestPostgresEvidenceModeSchemaFailsClosed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	torrent := torrentFixture("torrent-schema")
	if _, err := store.Create(ctx, torrent); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents SET evidence_mode='nope' WHERE id=$1`, torrent.ID); err == nil {
		t.Fatal("schema accepted an unknown evidence_mode")
	}
	// The origin row belongs to the intent's owner: the composite FK plus
	// UNIQUE(id, owner_id) reject any other owner binding in SQL.
	other := torrentFixture("torrent-other-owner")
	other.OwnerID = 1
	if _, err := store.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_intent_origins
	 (intent_id, owner_id, info_hash, file_index, file_offset, file_length)
	 VALUES ($1, 1, $2, $3, $4, $5)`,
		torrent.ID, torrent.Origin.InfoHash, torrent.Origin.FileIndex, torrent.Origin.Offset, torrent.Origin.Length); err == nil {
		t.Fatal("origin bound to a foreign owner was accepted")
	}
	for name, stmt := range map[string]string{
		"zero length":    `UPDATE publication_intent_origins SET file_length=0 WHERE intent_id='torrent-schema'`,
		"bad infohash":   `UPDATE publication_intent_origins SET info_hash='zz' WHERE intent_id='torrent-schema'`,
		"negative index": `UPDATE publication_intent_origins SET file_index=-1 WHERE intent_id='torrent-schema'`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("schema accepted %s", name)
		}
	}
	// Origins cannot outlive or precede their intent.
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_intent_origins
	 (intent_id, owner_id, info_hash, file_index, file_offset, file_length)
	 VALUES ('missing-intent', 0, 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', 0, 0, 1)`); err == nil {
		t.Fatal("origin without an intent was accepted")
	}
}

// BLOCKER 1 (independent review): before the 0016 guard, raw SQL could close
// a pieces intent under the manifest rule — 0012's CHECK only demands
// verification_digest = content_digest, and in pieces mode ContentDigest is
// the METAINFO digest (an admission artifact). That path is reachable by any
// writer outside the gated repository, notably a pre-0016 binary, which
// internal/db/edge.go tolerates against a newer schema. Migration 0016 now
// closes both doors IN SQL: a CHECK refuses remote_verified on pieces
// intents (the slice 3/3 observed-evidence transition will REPLACE this
// CHECK with one demanding the observed evidence), and a BEFORE UPDATE
// trigger refuses evidence_mode reclassification (0015's append-only
// pattern; same limit: not a guarantee against the table owner).
func TestPostgresSchemaRefusesClosingPiecesIntentByManifestRule(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("schema-close-pieces"))
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-schema-close", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object", Version: "generation"}); err != nil {
		t.Fatal(err)
	}
	// The strongest the manifest rule can offer: verification_digest =
	// content_digest, which in this mode is the metainfo's digest. The schema
	// itself must refuse to close the intent with it.
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents
	 SET state='remote_verified', verification_method='exact_version_full_read',
	     verification_algorithm=content_digest_algorithm, verification_digest=content_digest, verified_at=now()
	 WHERE id=$1`, created.ID); err == nil {
		t.Fatal("raw SQL closed a torrent_v1_pieces intent under the manifest rule")
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteCreated {
		t.Fatalf("state after refused close=%s, want remote_created", got.State)
	}
}

// evidence_mode is immutable in SQL: a raw UPDATE cannot reclassify a
// manifest intent as pieces (or the reverse) to dodge the closing CHECK.
func TestPostgresSchemaRefusesEvidenceModeReclassification(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.Create(ctx, stagedFixture()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Create(ctx, torrentFixture("schema-reclass-pieces")); err != nil {
		t.Fatal(err)
	}
	for name, stmt := range map[string]string{
		"manifest to pieces": `UPDATE publication_intents SET evidence_mode='torrent_v1_pieces' WHERE id='intent-fixture'`,
		"pieces to manifest": `UPDATE publication_intents SET evidence_mode='manifest_sha256' WHERE id='schema-reclass-pieces'`,
		"pieces to unknown":  `UPDATE publication_intents SET evidence_mode='piece_count' WHERE id='schema-reclass-pieces'`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err == nil {
			t.Fatalf("raw SQL reclassified evidence_mode (%s)", name)
		}
	}
}

// The closing CHECK must not break the legacy path: a manifest intent at
// remote_created is still closed by exactly the manifest rule the 0012 CHECK
// always demanded.
func TestPostgresSchemaKeepsManifestClosePathLegacy(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := stagedFixture()
	in.ID = "manifest-close-legacy"
	in.IdempotencyKey = "manifest-close-key"
	in.AssetID = "manifest-close-asset"
	created, err := store.Create(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := store.Claim(ctx, created.ID, nodeLeaseForIntent(t, store.db, created.ID), "worker-manifest-close", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	started, err := store.StartPublishing(ctx, leaseFor(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordRemoteCreated(ctx, leaseFor(t, started), RemoteObject{AccountID: created.TargetAccountID, ObjectID: "object", Version: "generation"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE publication_intents
	 SET state='remote_verified', verification_method='exact_version_full_read',
	     verification_algorithm=content_digest_algorithm, verification_digest=content_digest, verified_at=now()
	 WHERE id=$1`, created.ID); err != nil {
		t.Fatalf("legacy manifest close blocked by the 0016 CHECK: %v", err)
	}
	got, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != RemoteVerified || got.Verification == nil {
		t.Fatalf("legacy manifest intent=%+v", got)
	}
}
