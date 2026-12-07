package publicationintent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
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
