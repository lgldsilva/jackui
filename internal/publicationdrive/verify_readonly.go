package publicationdrive

// READ-ONLY VERIFY ADAPTER — the read-only publicationverify.Provider a
// readback executes through. It binds one Provider to exactly one derived
// expectation's identity: Lookup and OpenVersion refuse any account, object
// or revision outside the binding BEFORE any HTTP request is issued, so a
// readback can never be steered onto another object or version, and the
// adapter exposes no write surface at all (by construction: it has only
// these two methods and holds the Provider unexported). The underlying
// Provider's Lookup/OpenVersion keep their own fail-closed guarantees —
// authenticated account, journal-bound destination, untrashed object inside
// the authorized folder, retained (keepForever) revision — and drive only
// GETs; the adapter adds the identity fence in front of them.

import (
	"context"
	"errors"
	"io"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// ErrReadbackBinding: the readback request named an identity outside the
// expectation the adapter was bound to. Refused before any network I/O.
var ErrReadbackBinding = errors.New("readback request outside the bound expectation")

// ReadOnlyVerify exposes a Provider's Lookup/OpenVersion as a
// publicationverify.Provider, fenced to one identity. Construct with
// NewReadOnlyVerify; the zero value is unusable.
type ReadOnlyVerify struct {
	inner *Provider
	bound publicationverify.Expectation
}

// NewReadOnlyVerify binds p to the expectation's identity. The binding must
// carry a non-empty account, object and version (the exact revision a
// journaled digest names); anything else is ErrReadbackBinding — the same
// sentinel the fence itself returns, naming the actual cause (an unusable
// binding), not a generic unsupported-configuration error.
func NewReadOnlyVerify(p *Provider, bound publicationverify.Expectation) (*ReadOnlyVerify, error) {
	if p == nil || bound.AccountID == "" || bound.ObjectID == "" || bound.Version == "" {
		return nil, ErrReadbackBinding
	}
	return &ReadOnlyVerify{inner: p, bound: bound}, nil
}

// Lookup returns the bound object's head metadata, refusing any other
// identity before any HTTP request.
func (r *ReadOnlyVerify) Lookup(ctx context.Context, accountID, objectID string) (publicationverify.Metadata, error) {
	if r == nil || r.inner == nil || accountID != r.bound.AccountID || objectID != r.bound.ObjectID {
		return publicationverify.Metadata{}, ErrReadbackBinding
	}
	return r.inner.Lookup(ctx, accountID, objectID)
}

// OpenVersion returns the bound object's bound revision bytes, refusing any
// other identity or version before any HTTP request.
func (r *ReadOnlyVerify) OpenVersion(ctx context.Context, accountID, objectID, version string) (io.ReadCloser, error) {
	if r == nil || r.inner == nil || accountID != r.bound.AccountID || objectID != r.bound.ObjectID || version != r.bound.Version {
		return nil, ErrReadbackBinding
	}
	return r.inner.OpenVersion(ctx, accountID, objectID, version)
}
