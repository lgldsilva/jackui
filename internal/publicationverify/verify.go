// Package publicationverify verifies a published immutable provider object
// against the identity, version, size, and full SHA-256 digest recorded for it.
// It contains no provider credentials; the Drive adapter that serves it is
// publicationdrive (ReadOnlyVerify and the Provider's exact-revision reads).
// Used only by publicationintent and publicationdrive; nothing in cmd/
// reaches it.
package publicationverify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	ErrInvalidExpectation = errors.New("invalid publication verification expectation")
	ErrIdentityMismatch   = errors.New("provider object identity mismatch")
	ErrAccountMismatch    = errors.New("provider account identity mismatch")
	ErrVersionMismatch    = errors.New("provider object version mismatch")
	ErrSizeMismatch       = errors.New("provider object size mismatch")
	ErrDigestMismatch     = errors.New("provider object digest mismatch")
	ErrProviderResponse   = errors.New("provider returned an invalid response")
)

// Expectation is a durable object identity captured from the staged source.
type Expectation struct {
	AccountID string
	ObjectID  string
	Version   string
	Size      int64
	SHA256    string
}

// Metadata is returned by the provider for an exact object. Version must be a
// provider-issued immutable generation/version, not a path or wall-clock time.
type Metadata struct {
	AccountID string
	ObjectID  string
	Version   string
	Size      int64
}

// Provider must bind LookUp and OpenVersion to the same authenticated account
// and must return the exact immutable version requested. Implementations must
// honor context cancellation and must never silently serve the latest version.
type Provider interface {
	Lookup(ctx context.Context, accountID, objectID string) (Metadata, error)
	OpenVersion(ctx context.Context, accountID, objectID, version string) (io.ReadCloser, error)
}

// Result reports what was verified; it is not a durable publication record.
type Result struct {
	AccountID string
	ObjectID  string
	Version   string
	Size      int64
	SHA256    string
}

// Verify checks metadata both before and after a full bounded read of the exact
// immutable version. It consumes at most expected.Size+1 bytes, so oversized
// responses fail without unbounded reads. A production provider adapter must
// authenticate object/account ownership independently and guarantee exact
// version reads; absent those semantics, callers must fail closed.
func Verify(ctx context.Context, provider Provider, expected Expectation) (Result, error) {
	if err := validateExpectation(ctx, provider, expected); err != nil {
		return Result{}, err
	}
	if err := verifyCurrentMetadata(ctx, provider, expected, "before"); err != nil {
		return Result{}, err
	}
	body, err := provider.OpenVersion(ctx, expected.AccountID, expected.ObjectID, expected.Version)
	if err != nil {
		return Result{}, fmt.Errorf("open exact provider version: %w", err)
	}
	if body == nil {
		return Result{}, ErrProviderResponse
	}
	size, digest, err := verifyBody(ctx, body, expected)
	if err != nil {
		return Result{}, err
	}
	if err := verifyCurrentMetadata(ctx, provider, expected, "after"); err != nil {
		return Result{}, err
	}
	return Result{AccountID: expected.AccountID, ObjectID: expected.ObjectID, Version: expected.Version, Size: size, SHA256: digest}, nil
}

func validateExpectation(ctx context.Context, provider Provider, expected Expectation) error {
	if ctx == nil || provider == nil || expected.AccountID == "" || expected.ObjectID == "" || expected.Version == "" || expected.Size < 0 || expected.Size == int64(^uint64(0)>>1) || !validSHA256(expected.SHA256) {
		return ErrInvalidExpectation
	}
	return ctx.Err()
}

func verifyCurrentMetadata(ctx context.Context, provider Provider, expected Expectation, phase string) error {
	metadata, err := provider.Lookup(ctx, expected.AccountID, expected.ObjectID)
	if err != nil {
		return fmt.Errorf("provider metadata %s read: %w", phase, err)
	}
	return verifyMetadata(metadata, expected)
}

func verifyBody(ctx context.Context, body io.ReadCloser, expected Expectation) (int64, string, error) {
	h := sha256.New()
	read, readErr := io.Copy(h, io.LimitReader(body, expected.Size+1))
	closeErr := body.Close()
	if readErr != nil {
		return read, "", fmt.Errorf("read provider object: %w", readErr)
	}
	if closeErr != nil {
		return read, "", fmt.Errorf("close provider object: %w", closeErr)
	}
	if err := ctx.Err(); err != nil {
		return read, "", err
	}
	if read != expected.Size {
		return read, "", fmt.Errorf("%w: got %d want %d", ErrSizeMismatch, read, expected.Size)
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(digest, expected.SHA256) {
		return read, "", fmt.Errorf("%w: got %s", ErrDigestMismatch, digest)
	}
	return read, digest, nil
}

func verifyMetadata(got Metadata, expected Expectation) error {
	if got.AccountID != expected.AccountID {
		return fmt.Errorf("%w: got %q want %q", ErrAccountMismatch, got.AccountID, expected.AccountID)
	}
	if got.ObjectID != expected.ObjectID {
		return fmt.Errorf("%w: got %q want %q", ErrIdentityMismatch, got.ObjectID, expected.ObjectID)
	}
	if got.Version != expected.Version {
		return fmt.Errorf("%w: got %q want %q", ErrVersionMismatch, got.Version, expected.Version)
	}
	if got.Size != expected.Size {
		return fmt.Errorf("%w: got %d want %d", ErrSizeMismatch, got.Size, expected.Size)
	}
	return nil
}

func validSHA256(v string) bool {
	if len(v) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(v)
	return err == nil && len(decoded) == sha256.Size
}
