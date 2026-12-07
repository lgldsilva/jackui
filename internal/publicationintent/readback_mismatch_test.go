package publicationintent

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// corruptAfterUpload makes the provider hold different bytes of the same
// size at the revision it just created: the exact-version readback can only
// disagree, on every attempt.
func corruptAfterUpload(p *fixturePublisher) {
	p.afterUpload = func() { // runs under p.mu
		for k, r := range p.byObject {
			r.data = bytes.Repeat([]byte{0x5a}, len(r.data))
			p.byObject[k] = r
		}
	}
}

// assertReadbackFailedOnce: the intent failed terminally with a fixed reason,
// its remote identity journaled for reconciliation, and a second Execute
// neither reads the object again nor uploads.
func assertReadbackFailedOnce(t *testing.T, executor *Executor, provider *fixturePublisher, owner int64, id string, in Intent, err error) {
	t.Helper()
	if !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("err=%v, want the readback's ErrDigestMismatch", err)
	}
	if in.State != Failed || in.Failure != readbackMismatchReason || in.Remote == nil || in.Verification != nil {
		t.Fatalf("state=%s failure=%q remote=%+v verification=%+v, want failed with the fixed reason and the remote journaled", in.State, in.Failure, in.Remote, in.Verification)
	}
	if strings.Contains(in.Failure, "got ") {
		t.Fatalf("failure %q echoes the observed digest", in.Failure)
	}
	uploads, _, reads := provider.counts()
	again, err := executor.Execute(context.Background(), owner, id, "worker-again")
	if err == nil || again.State != Failed {
		t.Fatalf("second Execute: state=%s err=%v, want the failed intent refused", again.State, err)
	}
	if u, _, r := provider.counts(); u != uploads || r != reads {
		t.Fatalf("second Execute uploads %d→%d reads %d→%d, want no provider I/O", uploads, u, reads, r)
	}
}

func TestExecuteManifestReadbackMismatchFailsTerminally(t *testing.T) {
	content := []byte("manifest bytes the provider will not hold")
	_, executor, provider, _, _, created := executorFixture(t, content)
	corruptAfterUpload(provider)
	in, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1")
	assertReadbackFailedOnce(t, executor, provider, created.OwnerID, created.ID, in, err)
}

func TestExecutePiecesModeReadbackMismatchFailsTerminally(t *testing.T) {
	content := []byte("pieces bytes the provider will not hold")
	_, executor, provider, _, _, created := piecesFixture(t, content, "executor-pieces-readback-mismatch")
	p := provider.UploadProvider.(*fixturePublisher)
	corruptAfterUpload(p)
	in, err := executor.Execute(context.Background(), created.OwnerID, created.ID, "worker-1")
	assertReadbackFailedOnce(t, executor, p, created.OwnerID, created.ID, in, err)
}
