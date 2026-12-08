package publicationdrive

// END-TO-END READBACK (TestReadOnlyReadbackEndToEnd*): the full chain in ONE
// test — observed-digest journal (0015) written in PostgreSQL disposable →
// ReadbackExpectation → NewReadOnlyVerify (write-disabled provider) →
// publicationintent.VerifyReadback against the fake Drive HTTP — proving the
// packages compose: a journaled digest, and only it, decides what the Drive
// fake is held to; tampered bytes fail with ErrDigestMismatch; the method
// tally shows ONLY GETs reached Drive.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// e2eOrigin is a valid torrent_v1_pieces origin for the fixture file.
func e2eOrigin(size int64) publicationintent.OriginIdentity {
	return publicationintent.OriginIdentity{
		InfoHash:  strings.Repeat("ab", 20), // 40 lowercase hex chars
		FileIndex: 1,
		Offset:    0,
		Length:    size,
	}
}

// e2eBody is a ProvenBody over fixed bytes: one sequential pass, observed
// digest = the SHA-256 of the whole content, complete only when exactly size
// bytes flowed through its own Read.
type e2eBody struct {
	bytes.Reader
	data   []byte
	origin publicationintent.OriginIdentity
	read   int64
}

func (b *e2eBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.read += int64(n)
	return n, err
}

func (b *e2eBody) Origin() publicationintent.OriginIdentity { return b.origin }

func (b *e2eBody) Close() error { return nil }

func (b *e2eBody) Observed(size int64) (string, bool) {
	sum := sha256.Sum256(b.data)
	return hex.EncodeToString(sum[:]), b.read == size && size == int64(len(b.data))
}

// e2eStager supplies a body over the given content for the requested origin.
type e2eStager struct{ content []byte }

func (s *e2eStager) OpenProvenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (publicationintent.ProvenBody, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &e2eBody{Reader: *bytes.NewReader(s.content), data: s.content, origin: e2eOrigin(int64(len(s.content)))}, nil
}

// e2eFixtureIntent creates the intent, drives it to remote_created under a
// live lease, inserts the Drive upload journal row (0013) and journals one
// complete observation pass — the durable evidence the readback is derived
// from. Object/revision match the fake Drive fixture's file id.
func e2eFixtureIntent(t *testing.T, db *sql.DB, journal *publicationintent.ObservedDigestStore, content []byte) (string, publicationintent.OriginIdentity) {
	t.Helper()
	ctx := context.Background()
	intents, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	manifest := bytes.Repeat([]byte{0x11}, 32)
	in, err := intents.Create(ctx, publicationintent.Intent{
		ID: "intent-e2e-readback", IdempotencyKey: "key-e2e-readback", OwnerID: 7,
		SourceNodeID: "node-e2e", SourcePath: "/disposable/e2e/asset.bin",
		AssetID: "asset-e2e", AssetVersion: "v1",
		DestinationID: "dest-library", TargetAccountID: "drive-fixture@example.invalid",
		ContentSize: int64(len(content)), DigestAlgorithm: "sha256", ContentDigest: hex.EncodeToString(manifest),
	})
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := intents.Claim(ctx, in.ID, nodeLeaseOf(t, db, "node-e2e"), "worker-e2e", 30*1e9) // 30s
	if err != nil {
		t.Fatal(err)
	}
	started, err := intents.StartPublishing(ctx, leaseOf(t, claimed))
	if err != nil {
		t.Fatal(err)
	}
	object, revision := "readback-file-id", "rev-readback-1" // the fake Drive fixture's pinned revision
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_uploads
	 (account_id, destination_id, idempotency_key, drive_file_id, drive_folder_id, revision_id)
	 VALUES ($1,$2,$3,$4,$5,$6)
	 ON CONFLICT (account_id, destination_id, idempotency_key) DO UPDATE SET revision_id=EXCLUDED.revision_id`,
		in.TargetAccountID, in.DestinationID, "publication-intent:"+in.ID, object, "folder-id", revision); err != nil {
		t.Fatal(err)
	}
	withRemote, err := intents.RecordRemoteCreated(ctx, leaseOf(t, started),
		publicationintent.RemoteObject{AccountID: in.TargetAccountID, ObjectID: object, Version: revision})
	if err != nil {
		t.Fatal(err)
	}
	origin := e2eOrigin(int64(len(content)))
	pass, err := publicationintent.ObservePass(ctx, &e2eStager{content: content}, publicationintent.ObservedRequest{
		OwnerID: in.OwnerID, IntentID: in.ID, NodeID: "node-e2e", SourcePath: "/disposable/e2e/asset.bin",
		AssetID: "asset-e2e", AssetVersion: "v1",
		AccountID: in.TargetAccountID, DestinationID: in.DestinationID, Key: in.IdempotencyKey,
		Origin: origin,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := journal.Record(ctx, leaseOf(t, withRemote), pass,
		publicationintent.RemoteObject{AccountID: in.TargetAccountID, ObjectID: object, Version: revision}); err != nil {
		t.Fatal(err)
	}
	return in.ID, origin
}

func leaseOf(t *testing.T, in publicationintent.Intent) publicationintent.Lease {
	t.Helper()
	if in.Lease == nil {
		t.Fatal("intent has no live lease")
	}
	return *in.Lease
}

func TestReadOnlyReadbackEndToEndJournalToVerdict(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	journal, err := publicationintent.NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte{0x5A}, 4096)
	intentID, origin := e2eFixtureIntent(t, db, journal, content)

	srv, f := newReadonlyDrive(t, content) // serves exactly content, GET-only counted
	p := readonlyProvider(srv)             // EnableWrites:false
	ctx := context.Background()

	result, err := publicationintent.VerifyReadback(ctx, journal, intentID, origin,
		func(exp publicationverify.Expectation) (publicationverify.Provider, error) {
			// The production bind: the adapter is fenced to the SINGLE derived
			// expectation inside the binder — one derivation, one binding.
			return NewReadOnlyVerify(p, exp)
		})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	if result.SHA256 != hex.EncodeToString(sum[:]) || result.ObjectID != "readback-file-id" || result.Version != "rev-readback-1" {
		t.Fatalf("verdict=%+v", result)
	}
	gets, writes := f.counts()
	if writes != 0 || gets == 0 {
		t.Fatalf("method tally GET=%d writes=%d: readback must be GET-only", gets, writes)
	}
	t.Logf("drive method tally (e2e): GET=%d POST=0 PATCH=0 PUT=0 DELETE=0", gets)
}

func TestReadOnlyReadbackEndToEndTamperedBytesMismatch(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	journal, err := publicationintent.NewObservedDigestStore(db)
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte{0x5A}, 2048)
	intentID, origin := e2eFixtureIntent(t, db, journal, content)

	// Same metadata, different bytes on the wire: the journal's digest fails
	// the readback closed — no verdict, no state change anywhere.
	srv, f := newReadonlyDrive(t, bytes.Repeat([]byte{0x77}, len(content)))
	p := readonlyProvider(srv)

	_, err = publicationintent.VerifyReadback(context.Background(), journal, intentID, origin,
		func(exp publicationverify.Expectation) (publicationverify.Provider, error) {
			return NewReadOnlyVerify(p, exp)
		})
	if !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("err=%v want ErrDigestMismatch", err)
	}
	if _, w := f.counts(); w != 0 {
		t.Fatalf("Drive saw %d write request(s)", w)
	}
}
