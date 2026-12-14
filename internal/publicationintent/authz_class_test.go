package publicationintent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

// errAuthorizerOutage stands for an authorizer that could not answer (its
// database is down): not a refusal.
var errAuthorizerOutage = errors.New("fixture authorizer: database unavailable")

type errAuthorizer struct{ err error }

func (a errAuthorizer) Authorize(context.Context, Authorization) error { return a.err }

// Every authorization check the Executor wraps keeps the authorizer's own
// error in the chain next to ErrUnauthorized: a refusal (ErrAuthorizationRefused)
// stays distinguishable from an outage, which never reads as a refusal.
func TestAuthorizationErrorsKeepTheAuthorizerClass(t *testing.T) {
	in := Intent{OwnerID: 1, DestinationID: "dest", TargetAccountID: "acct", Remote: &RemoteObject{AccountID: "acct", ObjectID: "obj", Version: "v"}}
	bind := Authorization{PrincipalID: 1, DestinationID: "dest", AccountID: "acct"}
	checks := map[string]func(Authorizer) error{
		"authorize": func(a Authorizer) error { return (&Executor{Authorizer: a}).authorize(context.Background(), 1, in) },
		"read guard": func(a Authorizer) error {
			return authorizerReadGuard{authorizer: a, bind: bind}.AuthorizeRead(context.Background())
		},
		"stream read": func(a Authorizer) error {
			_, err := authorizedReadCloser{ctx: context.Background(), reader: bytes.NewReader([]byte("x")), authorizer: a, bind: bind}.Read(make([]byte, 1))
			return err
		},
		"verifier lookup": func(a Authorizer) error {
			_, err := authorizedVerifier{principalID: 1, intent: in, authorizer: a}.Lookup(context.Background(), "acct", "obj")
			return err
		},
		"verifier open": func(a Authorizer) error {
			_, err := authorizedVerifier{principalID: 1, intent: in, authorizer: a}.OpenVersion(context.Background(), "acct", "obj", "v")
			return err
		},
	}
	refusal := fmt.Errorf("%w: fixture grant missing", ErrAuthorizationRefused)
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			if err := check(errAuthorizer{refusal}); !errors.Is(err, ErrUnauthorized) || !errors.Is(err, ErrAuthorizationRefused) {
				t.Fatalf("refusal err=%v, want ErrUnauthorized AND ErrAuthorizationRefused in the chain", err)
			}
			err := check(errAuthorizer{errAuthorizerOutage})
			if !errors.Is(err, ErrUnauthorized) || !errors.Is(err, errAuthorizerOutage) || errors.Is(err, ErrAuthorizationRefused) {
				t.Fatalf("outage err=%v, want ErrUnauthorized with the outage, never a refusal", err)
			}
		})
	}
}

// The sanitized source projection keeps a refusal's class: a read refused
// by the authorizer during an observed pass still reads as a refusal.
func TestSanitizedSourceFailureKeepsTheRefusalClass(t *testing.T) {
	got := sanitizeSourceFailure(fmt.Errorf("%w: %w", ErrUnauthorized, fmt.Errorf("%w: /secret", ErrAuthorizationRefused)))
	if !errors.Is(got, ErrUnauthorized) || !errors.Is(got, ErrAuthorizationRefused) {
		t.Fatalf("sanitized %v, want ErrUnauthorized and ErrAuthorizationRefused", got)
	}
}

// The grant says where the owner may publish; SourceGuard says whether THIS
// source may leave the node. It is asked with the intent wherever the
// executor authorizes one, and keeps the same two classes.
func TestSourceGuardIsAskedWithTheIntent(t *testing.T) {
	in := Intent{ID: "intent-1", OwnerID: 1, DestinationID: "dest", TargetAccountID: "acct", SourcePath: "torrent/abc/0"}
	var seen Intent
	e := &Executor{Authorizer: allowAllAuthorizer{}, SourceGuard: func(_ context.Context, got Intent) error { seen = got; return nil }}
	if err := e.authorize(context.Background(), 1, in); err != nil || seen.ID != in.ID || seen.SourcePath != in.SourcePath {
		t.Fatalf("allowed source: err=%v, guard saw %+v", err, seen)
	}
	refusal := fmt.Errorf("%w: the folder withholds publication", ErrAuthorizationRefused)
	e.SourceGuard = func(context.Context, Intent) error { return refusal }
	if err := e.authorize(context.Background(), 1, in); !errors.Is(err, ErrUnauthorized) || !errors.Is(err, ErrAuthorizationRefused) {
		t.Fatalf("refused source err=%v, want ErrUnauthorized AND ErrAuthorizationRefused", err)
	}
	e.SourceGuard = func(context.Context, Intent) error { return errAuthorizerOutage }
	if err := e.authorize(context.Background(), 1, in); !errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrAuthorizationRefused) {
		t.Fatalf("outage err=%v, want ErrUnauthorized, never a refusal", err)
	}
	// The grant is asked first: the guard never speaks for a principal the
	// authorizer already refused, nor for somebody else's intent.
	asked := false
	e = &Executor{Authorizer: errAuthorizer{refusal}, SourceGuard: func(context.Context, Intent) error { asked = true; return nil }}
	if err := e.authorize(context.Background(), 1, in); err == nil || asked {
		t.Fatalf("refused grant: err=%v, guard asked=%t", err, asked)
	}
	if err := e.authorize(context.Background(), 2, in); !errors.Is(err, ErrUnauthorized) || asked {
		t.Fatalf("another principal: err=%v, guard asked=%t", err, asked)
	}
}

// A refused source stops the intent before the claim and before any I/O, and
// leaves it as it was: it runs again once the rule is lifted.
func TestExecuteRefusedSourceTouchesNothing(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	store, err := NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	created, err := store.Create(ctx, torrentFixture("executor-refused-source"))
	if err != nil {
		t.Fatal(err)
	}
	provider := newFixturePublisher()
	executor := &Executor{Store: store, Node: nodeLeaseForIntent(t, store.db, created.ID), Provider: provider, Stager: &fixtureStager{},
		Authorizer: allowAllAuthorizer{}, LeaseTTL: time.Minute,
		SourceGuard: func(context.Context, Intent) error { return fmt.Errorf("%w: fixture rule", ErrAuthorizationRefused) }}
	got, err := executor.Execute(ctx, created.OwnerID, created.ID, "worker-refused-source")
	if !errors.Is(err, ErrAuthorizationRefused) || got.ID != "" {
		t.Fatalf("Execute = %+v, %v; want the empty intent and a refusal", got, err)
	}
	after, err := store.Get(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != Staged || after.Revision != created.Revision || after.Lease != nil {
		t.Fatalf("a refused source changed the intent: %+v", after)
	}
	if uploads, keyLookups, reads := provider.counts(); uploads != 0 || keyLookups != 0 || reads != 0 {
		t.Fatalf("provider contacted: uploads=%d lookups=%d reads=%d", uploads, keyLookups, reads)
	}
}
