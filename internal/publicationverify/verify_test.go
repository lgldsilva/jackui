package publicationverify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"testing"
)

type fixtureProvider struct {
	metadata      []Metadata
	data          []byte
	openErr       error
	openAccount   string
	openID        string
	openVer       string
	lookupAccount string
	lookupID      string
	lookups       int
}

func (p *fixtureProvider) Lookup(_ context.Context, accountID, objectID string) (Metadata, error) {
	p.lookupAccount, p.lookupID = accountID, objectID
	index := p.lookups
	p.lookups++
	if index >= len(p.metadata) {
		index = len(p.metadata) - 1
	}
	return p.metadata[index], nil
}

func (p *fixtureProvider) OpenVersion(_ context.Context, accountID, id, version string) (io.ReadCloser, error) {
	p.openAccount, p.openID, p.openVer = accountID, id, version
	if p.openErr != nil {
		return nil, p.openErr
	}
	return io.NopCloser(bytes.NewReader(p.data)), nil
}

func fixtureExpected(data []byte) Expectation {
	sum := sha256.Sum256(data)
	return Expectation{AccountID: "acct-fixture", ObjectID: "obj-42", Version: "generation-7", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

func fixtureMetadata(e Expectation) Metadata {
	return Metadata{AccountID: e.AccountID, ObjectID: e.ObjectID, Version: e.Version, Size: e.Size}
}

func TestVerifyExactProviderObjectVersionAndFullDigest(t *testing.T) {
	data := []byte("disposable published media object")
	expected := fixtureExpected(data)
	meta := fixtureMetadata(expected)
	provider := &fixtureProvider{metadata: []Metadata{meta, meta}, data: data}
	got, err := Verify(context.Background(), provider, expected)
	if err != nil {
		t.Fatal(err)
	}
	if got.ObjectID != expected.ObjectID || got.AccountID != expected.AccountID || got.Version != expected.Version || got.Size != expected.Size || got.SHA256 != expected.SHA256 {
		t.Fatalf("verified result=%+v want expectation=%+v", got, expected)
	}
	if provider.lookupAccount != expected.AccountID || provider.lookupID != expected.ObjectID || provider.openAccount != expected.AccountID || provider.openID != expected.ObjectID || provider.openVer != expected.Version || provider.lookups != 2 {
		t.Fatalf("provider operations id=%q version=%q lookups=%d", provider.openID, provider.openVer, provider.lookups)
	}
}

func TestVerifyRejectsMetadataIdentityVersionAndSizeMismatch(t *testing.T) {
	expected := fixtureExpected([]byte("object"))
	base := fixtureMetadata(expected)
	cases := []struct {
		name string
		meta Metadata
		want error
	}{
		{"account", Metadata{AccountID: "other-account", ObjectID: base.ObjectID, Version: base.Version, Size: base.Size}, ErrAccountMismatch},
		{"object id", Metadata{AccountID: base.AccountID, ObjectID: "other-object", Version: base.Version, Size: base.Size}, ErrIdentityMismatch},
		{"version", Metadata{AccountID: base.AccountID, ObjectID: base.ObjectID, Version: "new-generation", Size: base.Size}, ErrVersionMismatch},
		{"size", Metadata{AccountID: base.AccountID, ObjectID: base.ObjectID, Version: base.Version, Size: base.Size + 1}, ErrSizeMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &fixtureProvider{metadata: []Metadata{tc.meta}, data: []byte("object")}
			if _, err := Verify(context.Background(), provider, expected); !errors.Is(err, tc.want) {
				t.Fatalf("Verify error=%v want %v", err, tc.want)
			}
			if provider.openID != "" {
				t.Fatal("opened object before metadata identity was verified")
			}
		})
	}
}

func TestVerifyRejectsProviderVersionChangeDuringRead(t *testing.T) {
	data := []byte("object")
	expected := fixtureExpected(data)
	before := fixtureMetadata(expected)
	after := before
	after.Version = "replacement-version"
	provider := &fixtureProvider{metadata: []Metadata{before, after}, data: data}
	if _, err := Verify(context.Background(), provider, expected); !errors.Is(err, ErrVersionMismatch) {
		t.Fatalf("Verify error=%v want ErrVersionMismatch", err)
	}
}

func TestVerifyRejectsShortLongAndWrongDigestBodies(t *testing.T) {
	expected := fixtureExpected([]byte("expected"))
	cases := []struct {
		name string
		data []byte
		want error
	}{
		{"short", []byte("expect"), ErrSizeMismatch},
		{"long", []byte("expected-and-extra"), ErrSizeMismatch},
		{"same size different bytes", []byte("replace!"), ErrDigestMismatch},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta := fixtureMetadata(expected)
			provider := &fixtureProvider{metadata: []Metadata{meta, meta}, data: tc.data}
			if _, err := Verify(context.Background(), provider, expected); !errors.Is(err, tc.want) {
				t.Fatalf("Verify error=%v want %v", err, tc.want)
			}
		})
	}
}

func TestVerifyFailsClosedOnInvalidInputAndProviderError(t *testing.T) {
	expected := fixtureExpected([]byte("object"))
	if _, err := Verify(context.Background(), nil, expected); !errors.Is(err, ErrInvalidExpectation) {
		t.Fatalf("nil provider error=%v", err)
	}
	invalid := expected
	invalid.SHA256 = "partial"
	if _, err := Verify(context.Background(), &fixtureProvider{}, invalid); !errors.Is(err, ErrInvalidExpectation) {
		t.Fatalf("invalid digest error=%v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Verify(cancelled, &fixtureProvider{}, expected); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context error=%v", err)
	}
}
