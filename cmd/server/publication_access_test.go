package main

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type fakeSources struct {
	paths []string
	err   error
	asked []any
}

func (f *fakeSources) SourcePaths(_ context.Context, userID int, hash string, index int) ([]string, error) {
	f.asked = []any{userID, hash, index}
	return f.paths, f.err
}

// The queue asks the folder rules about the owner's own copy of the file,
// wherever it was moved since the request.
func TestPublicationSourceGuard(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	local := publicationintent.Intent{OwnerID: 7, SourcePath: "torrent/" + hash + "/3"}
	refused := map[string]bool{"/mnt/common/Kept/Pack": true}
	var policyErr error
	access := publicationAccess{source: func(_ context.Context, userID int64, path string) (bool, error) {
		if userID != 7 {
			t.Errorf("asked about user %d, want the intent's owner", userID)
		}
		return !refused[path], policyErr
	}}
	ctx := context.Background()

	src := &fakeSources{paths: []string{"/mnt/common/Open/three.mkv"}}
	guard := access.sourceGuard(src)
	if err := guard(ctx, local); err != nil || src.asked[0] != 7 || src.asked[1] != hash || src.asked[2] != 3 {
		t.Fatalf("allowed copy: err=%v, asked %v", err, src.asked)
	}
	src.paths = append(src.paths, "/mnt/common/Kept/Pack")
	if err := guard(ctx, local); !errors.Is(err, publicationintent.ErrAuthorizationRefused) {
		t.Fatalf("one copy sits in a folder that withholds publication: err=%v, want a refusal", err)
	}
	policyErr = errors.New("mount away")
	if err := guard(ctx, local); err == nil || errors.Is(err, publicationintent.ErrAuthorizationRefused) {
		t.Fatalf("a policy that could not answer is not a refusal: %v", err)
	}
	policyErr, src.err = nil, errors.New("database away")
	if err := guard(ctx, local); !errors.Is(err, src.err) {
		t.Fatalf("a failed lookup must stop the intent: %v", err)
	}
	src.err, src.asked = nil, nil
	if err := guard(ctx, publicationintent.Intent{OwnerID: 7, SourcePath: "swarm/" + hash + "/3"}); err != nil || src.asked != nil {
		t.Fatalf("a swarm source reads no local file: err=%v, asked %v", err, src.asked)
	}
	if (publicationAccess{}).sourceGuard(src) != nil {
		t.Fatal("without an access policy there is no guard")
	}
}

func TestAccessForPublicationWithoutAuth(t *testing.T) {
	if a := accessForPublication(&appDeps{}); a.account != nil || a.source != nil {
		t.Fatal("authentication off: the pipeline must not be asked anything new")
	}
}

// The composed pipeline puts the access policy in front of the queue's own
// authorizer: a granted account whose "drive" permission is gone is refused
// by the very object the executor and the seed requests ask.
func TestPublicationAuthorizerAsksTheAccessPolicy(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	cfg := &config.Config{Publication: publicationCfg(t)}
	cfg.Auth.Enabled = true
	ctx := context.Background()
	var uid int64
	if err := db.QueryRowContext(ctx, `INSERT INTO users (username, password_hash, role, status) VALUES ('ana', 'x', 'user', 'active') RETURNING id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, enabled) VALUES ('acct', 'library', 'folder-1', true)`,
		`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) SELECT id, 'acct', 'library' FROM users WHERE username = 'ana'`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	allowed := true
	pub, err := newPublication(cfg, db, publicationHost{dataDir: t.TempDir(), peerPort: 42069, torrents: &fakeTorrents{},
		access: publicationAccess{account: func(context.Context, int64) (bool, error) { return allowed, nil }}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pub.close)
	bind := publicationintent.Authorization{PrincipalID: uid, AccountID: "acct", DestinationID: "library"}
	allowed = false
	if err := pub.seeds.Authorizer.Authorize(ctx, bind); !errors.Is(err, publicationintent.ErrAuthorizationRefused) {
		t.Fatalf("granted, but the policy says no: err=%v, want a refusal", err)
	}
	allowed = true
	if err := pub.seeds.Authorizer.Authorize(ctx, bind); err != nil {
		t.Fatalf("granted and allowed: %v", err)
	}
}

// The download row can disappear while its publication waits in the queue.
// With no record of where the copy is, no folder rule can be applied to it:
// the question goes to the policy with no path, which refuses when active.
func TestPublicationSourceGuardWithoutARecordedCopy(t *testing.T) {
	in := publicationintent.Intent{OwnerID: 7, SourcePath: "torrent/0123456789abcdef0123456789abcdef01234567/3"}
	for name, active := range map[string]bool{"active policy": true, "inactive policy": false} {
		t.Run(name, func(t *testing.T) {
			asked := []string{}
			p := publicationAccess{source: func(_ context.Context, _ int64, path string) (bool, error) {
				asked = append(asked, path)
				return !active, nil
			}}
			err := p.sourceGuard(&fakeSources{})(context.Background(), in)
			if len(asked) != 1 || asked[0] != "" {
				t.Fatalf("asked about %q, want one question without a path", asked)
			}
			if refused := errors.Is(err, publicationintent.ErrAuthorizationRefused); refused != active || (err == nil) == active {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
