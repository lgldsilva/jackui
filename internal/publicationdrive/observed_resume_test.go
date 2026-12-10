package publicationdrive

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// resumableDriveBody is an observedDriveBody holding one checkpoint: asked
// to resume at or after it, it jumps there instead of re-reading the prefix.
type resumableDriveBody struct {
	*observedDriveBody
	checkpoint int64
	resumeErr  error
	read       int64 // bytes delivered through Read
	asked      []int64
}

func (b *resumableDriveBody) Read(p []byte) (int, error) {
	n, err := b.observedDriveBody.Read(p)
	b.read += int64(n)
	return n, err
}

func (b *resumableDriveBody) ResumeTo(_ context.Context, offset int64) (int64, error) {
	b.asked = append(b.asked, offset)
	if b.resumeErr != nil {
		return 0, b.resumeErr
	}
	if b.checkpoint > offset {
		return 0, nil
	}
	b.off = b.checkpoint
	return b.checkpoint, nil
}

type resumableDriveStager struct {
	inner      *observedDriveStager
	checkpoint int64
	resumeErr  error
	bodies     []*resumableDriveBody
}

func (s *resumableDriveStager) OpenProvenBody(ctx context.Context, n, p, a, v string) (publicationintent.ProvenBody, error) {
	body, _ := s.inner.OpenProvenBody(ctx, n, p, a, v)
	b := &resumableDriveBody{observedDriveBody: body.(*observedDriveBody), checkpoint: s.checkpoint, resumeErr: s.resumeErr}
	s.bodies = append(s.bodies, b)
	return b, nil
}

// TestDriveResumeJumpsToTheBodyCheckpointInsteadOfReReadingThePrefix: Drive
// acknowledged 5 bytes; the body holds a checkpoint at 3, so the adapter
// reads only bytes [3,5) to discard and sends the rest — and the pass still
// observes the whole file's digest, which the exact readback accepts.
func TestDriveResumeJumpsToTheBodyCheckpointInsteadOfReReadingThePrefix(t *testing.T) {
	content := bytes.Repeat([]byte("resumed-over-drive-308, "), 64)
	provider, fake, inner := newFakeDriveProvider(t, content, &memoryState{})
	stager := &resumableDriveStager{inner: inner, checkpoint: 3}
	req := driveObservedRequest(int64(len(content)))
	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, req, nil, 0)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	body := stager.bodies[0]
	if len(body.asked) != 1 || body.asked[0] != driveAcknowledge {
		t.Fatalf("ResumeTo asked %v, want once at the acknowledged offset %d", body.asked, driveAcknowledge)
	}
	if body.read != int64(len(content))-3 || fake.dataPUTs != 1 {
		t.Fatalf("body delivered %d bytes, dataPUTs=%d; want everything after the checkpoint once", body.read, fake.dataPUTs)
	}
	if pass := obs.Pass(); !pass.Complete() || pass.SHA256() != sha256Hex(content) {
		t.Fatalf("pass=%+v, want the whole file's digest", pass)
	}
	if err := readback(context.Background(), provider, obs.Remote(), obs.Pass()); err != nil {
		t.Fatalf("readback: %v", err)
	}
}

// TestDriveResumeFailureIsTheSourceVerdictAndSendsNothing: a body that fails
// to resume fails the attempt as the source, before the data PUT.
func TestDriveResumeFailureIsTheSourceVerdictAndSendsNothing(t *testing.T) {
	content := bytes.Repeat([]byte("resume-failure, "), 32)
	provider, fake, inner := newFakeDriveProvider(t, content, &memoryState{})
	stager := &resumableDriveStager{inner: inner, checkpoint: 3, resumeErr: io.ErrUnexpectedEOF}
	obs, err := publicationintent.UploadObserved(context.Background(), provider, stager, driveObservedRequest(int64(len(content))), nil, 0)
	if !errors.Is(err, publicationintent.ErrStreamSource) || obs.Pass().Complete() {
		t.Fatalf("err=%v pass=%v, want the source's verdict and no pass", err, obs.Pass().Complete())
	}
	if fake.putAttempts != 0 {
		t.Fatalf("data PUTs=%d after a failed resume", fake.putAttempts)
	}
}

// TestResumeToOnAStoppedTracker: once the adapter stopped the body, a resume
// is refused like a read.
func TestResumeToOnAStoppedTracker(t *testing.T) {
	tr := &bodyReadTracker{body: &resumableReaderFunc{}}
	tr.stop()
	if _, err := tr.resumeTo(5); !errors.Is(err, errSourceStopped) {
		t.Fatalf("stopped: %v", err)
	}
	plain := &bodyReadTracker{body: bytes.NewReader(nil)}
	if n, err := plain.resumeTo(5); n != 0 || err != nil {
		t.Fatalf("plain reader: %d, %v", n, err)
	}
	lying := &bodyReadTracker{body: &resumableReaderFunc{n: 6}}
	if _, err := lying.resumeTo(5); err == nil || lying.failure() == nil {
		t.Fatalf("a jump past the offset was accepted: %v", err)
	}
}

type resumableReaderFunc struct{ n int64 }

func (r *resumableReaderFunc) Read([]byte) (int, error)      { return 0, io.EOF }
func (r *resumableReaderFunc) ResumeTo(int64) (int64, error) { return r.n, nil }
