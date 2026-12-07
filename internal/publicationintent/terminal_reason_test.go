package publicationintent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// secretSourceDetail stands for what a source error may carry (a staging
// path): the stored failure must never echo it.
const secretSourceDetail = "/secret/staging/part-b.bin"

// A proven source mismatch surfaced through the sanitized source projection
// ("streaming body failed") is stored under the fixed, informative reason —
// never the projection's uninformative text nor the source's detail.
func TestExecutePiecesModeSourceMismatchStoresFixedReason(t *testing.T) {
	content := []byte("disposable pieces-mode mismatch reported by the stager")
	store, executor, _, stager, _, created := piecesFixture(t, content, "executor-pieces-mismatch-reason")
	stager.err = fmt.Errorf("%w: %s", ErrSourceMismatch, secretSourceDetail)

	if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1"); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrSourceMismatch", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Failed || in.Failure != sourceMismatchReason {
		t.Fatalf("state=%s failure=%q, want failed with %q", in.State, in.Failure, sourceMismatchReason)
	}
}

// An incomplete pass behind a provider success is stored under its fixed
// reason: the remote object's identity is journaled on the row, never
// repeated in the failure text.
func TestExecutePiecesModeIncompleteStreamStoresFixedReason(t *testing.T) {
	content := []byte("disposable pieces-mode provider that stops reading early")
	store, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-incomplete-reason")
	provider.UploadProvider = &partialProvider{fixturePublisher: newFixturePublisher(), n: 4}

	if _, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1"); !errors.Is(err, ErrIncompleteStream) {
		t.Fatalf("err=%v, want ErrIncompleteStream", err)
	}
	in, err := store.Get(context.Background(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if in.State != Failed || in.Remote == nil || in.Failure != incompleteStreamReason {
		t.Fatalf("state=%s remote=%+v failure=%q, want failed with the remote journaled and %q", in.State, in.Remote, in.Failure, incompleteStreamReason)
	}
	if strings.Contains(in.Failure, in.Remote.ObjectID) {
		t.Fatalf("failure %q echoes the provider's object id", in.Failure)
	}
}
