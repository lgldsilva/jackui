package publicationintent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

// resumableFixtureBody is a provenFixtureBody that holds one checkpoint at
// `checkpoint` bytes: ResumeTo jumps there (or not at all when the offset is
// before it). resumeErr / claim force a failing or lying ResumeTo.
type resumableFixtureBody struct {
	*provenFixtureBody
	checkpoint int64
	resumeErr  error
	claim      int64 // when > 0, what ResumeTo reports instead of the truth
	resumes    []int64
}

func (b *resumableFixtureBody) ResumeTo(_ context.Context, offset int64) (int64, error) {
	b.resumes = append(b.resumes, offset)
	if b.resumeErr != nil {
		return 0, b.resumeErr
	}
	if b.claim > 0 {
		return b.claim, nil
	}
	if b.checkpoint > offset {
		return 0, nil
	}
	b.off = b.checkpoint
	return b.checkpoint, nil
}

// resumableStager hands out one resumableFixtureBody per attempt.
type resumableStager struct {
	make   func() *resumableFixtureBody
	bodies []*resumableFixtureBody
}

func (s *resumableStager) OpenProvenBody(context.Context, string, string, string, string) (ProvenBody, error) {
	b := s.make()
	s.bodies = append(s.bodies, b)
	return b, nil
}

// resumingProvider acknowledges `ack` bytes of an earlier session: it asks the
// body to resume there, reads (and drops) the bytes between the jump and ack,
// then stores ack bytes of the content it already had plus what it read.
type resumingProvider struct {
	*fixturePublisher
	ack       int64
	content   []byte
	jumped    int64
	readAfter int64
	resumeErr error
}

func (p *resumingProvider) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (RemoteObject, error) {
	rr, ok := body.(ResumableReader)
	if !ok {
		return RemoteObject{}, errors.New("upload body is not resumable")
	}
	jumped, err := rr.ResumeTo(p.ack)
	p.jumped, p.resumeErr = jumped, err
	if err != nil {
		return RemoteObject{}, err
	}
	if _, err := io.CopyN(io.Discard, body, p.ack-jumped); err != nil {
		return RemoteObject{}, err
	}
	rest, err := io.ReadAll(body)
	if err != nil {
		return RemoteObject{}, err
	}
	p.readAfter = p.ack - jumped + int64(len(rest))
	stored := append(append([]byte(nil), p.content[:p.ack]...), rest...)
	return p.fixturePublisher.Upload(ctx, account, destination, key, size, bytes.NewReader(stored))
}

func resumeContent() []byte {
	b := make([]byte, 200)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

// TestUploadObservedResumesFromACheckpointWithoutReReadingThePrefix: the
// provider acknowledged 120 bytes; the body holds a checkpoint at 100, so
// only bytes [100,200) cross the body — and the pass still observes the
// digest of the WHOLE file, which the exact readback holds the remote to.
func TestUploadObservedResumesFromACheckpointWithoutReReadingThePrefix(t *testing.T) {
	content := resumeContent()
	req := provenFixtureRequest(int64(len(content)))
	provider := &resumingProvider{fixturePublisher: newFixturePublisher(), ack: 120, content: content}
	stager := &resumableStager{make: func() *resumableFixtureBody {
		return &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}
	}}
	g := &guard{allow: 1 << 20}
	obs, err := UploadObserved(context.Background(), provider, stager, req, g, 0)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	completePass(t, obs.Pass(), req, sha256Hex(content), 1)
	if provider.jumped != 100 || provider.readAfter != 100 {
		t.Fatalf("jumped=%d read=%d, want a jump to 100 and 100 bytes read", provider.jumped, provider.readAfter)
	}
	if err := readback(t, context.Background(), provider, obs.Remote(), obs.Pass()); err != nil {
		t.Fatalf("readback: %v", err)
	}
	if g.calls == 0 {
		t.Fatal("ResumeTo skipped the read guard")
	}
}

// TestResumeToIsANoOpOutsideAFreshResumableBody: a body that is not
// resumable, an offset out of range, or a body already read resumes nothing
// and the provider reads the prefix as before.
func TestResumeToIsANoOpOutsideAFreshResumableBody(t *testing.T) {
	content := resumeContent()
	req := provenFixtureRequest(int64(len(content)))
	plain := &resumingProvider{fixturePublisher: newFixturePublisher(), ack: 120, content: content}
	obs, err := UploadObserved(context.Background(), plain, &provenFixtureStager{open: bytesBody(content)}, req, nil, 0)
	if err != nil || plain.jumped != 0 || plain.readAfter != 200 {
		t.Fatalf("plain body: err=%v jumped=%d read=%d", err, plain.jumped, plain.readAfter)
	}
	completePass(t, obs.Pass(), req, sha256Hex(content), 1)

	for _, ack := range []int64{0, -1, 201} {
		r := &observedUploadReader{ctx: context.Background(), body: &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}, size: 200, remaining: 200}
		if n, err := r.ResumeTo(ack); n != 0 || err != nil {
			t.Fatalf("ack %d: ResumeTo = %d, %v", ack, n, err)
		}
	}
	// Drive acknowledged every byte (its final answer lost): still resumable.
	whole := &observedUploadReader{ctx: context.Background(), body: &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}, size: 200, remaining: 200}
	if n, err := whole.ResumeTo(200); n != 100 || err != nil || whole.remaining != 100 {
		t.Fatalf("ack = size: ResumeTo = %d, %v (remaining %d)", n, err, whole.remaining)
	}
	body := &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}
	r := &observedUploadReader{ctx: context.Background(), body: body, size: 200, remaining: 200}
	if _, err := r.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	if n, err := r.ResumeTo(150); n != 0 || err != nil || len(body.resumes) != 0 {
		t.Fatalf("after a read: ResumeTo = %d, %v (body asked %v)", n, err, body.resumes)
	}
	// A checkpoint after the acknowledged offset is not used.
	late := &resumingProvider{fixturePublisher: newFixturePublisher(), ack: 50, content: content}
	stager := &resumableStager{make: func() *resumableFixtureBody {
		return &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}
	}}
	if obs, err := UploadObserved(context.Background(), late, stager, req, nil, 0); err != nil || late.jumped != 0 || !obs.Pass().Complete() {
		t.Fatalf("late checkpoint: err=%v jumped=%d", err, late.jumped)
	}
}

// TestResumeToFailuresEndTheAttemptWithoutEvidence: a body whose ResumeTo
// fails, that claims a jump past the offset, or a guard that refuses, fails
// the attempt as the source's verdict, with no pass.
func TestResumeToFailuresEndTheAttemptWithoutEvidence(t *testing.T) {
	content := resumeContent()
	req := provenFixtureRequest(int64(len(content)))
	cases := map[string]struct {
		body  func() *resumableFixtureBody
		guard ReadGuard
		want  error
	}{
		"body fails": {body: func() *resumableFixtureBody {
			return &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), resumeErr: io.ErrUnexpectedEOF}
		}, want: io.ErrUnexpectedEOF},
		"body lies": {body: func() *resumableFixtureBody {
			return &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), claim: 121}
		}, want: ErrStreamSource},
		"guard refuses": {body: func() *resumableFixtureBody {
			return &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}
		}, guard: &guard{err: ErrUnauthorized}, want: ErrUnauthorized},
	}
	for name, c := range cases {
		provider := &resumingProvider{fixturePublisher: newFixturePublisher(), ack: 120, content: content}
		obs, err := UploadObserved(context.Background(), provider, &resumableStager{make: c.body}, req, c.guard, 0)
		if !errors.Is(err, c.want) || obs.Pass().Complete() {
			t.Errorf("%s: err=%v pass=%v, want %v and no pass", name, err, obs.Pass().Complete(), c.want)
		}
		if provider.resumeErr == nil {
			t.Errorf("%s: ResumeTo did not fail", name)
		}
	}
	// The failure is terminal: a second ResumeTo (or Read) repeats it.
	provider := &resumingProvider{fixturePublisher: newFixturePublisher(), ack: 120, content: content}
	r := &observedUploadReader{ctx: context.Background(), body: &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), resumeErr: io.ErrUnexpectedEOF}, size: 200, remaining: 200}
	_, first := r.ResumeTo(provider.ack)
	if _, again := r.ResumeTo(provider.ack); !errors.Is(again, io.ErrUnexpectedEOF) || !errors.Is(first, io.ErrUnexpectedEOF) {
		t.Fatalf("first=%v again=%v", first, again)
	}
}

// TestResumeToOnASealedOrBusyReader: once the attempt is finished the reader
// refuses (and a call that finds it sealed closes the body); an overlapping
// call is refused too.
func TestResumeToOnASealedOrBusyReader(t *testing.T) {
	content := resumeContent()
	body := &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}
	r := &observedUploadReader{ctx: context.Background(), cancel: func() {}, body: body, size: 200, remaining: 200}
	r.finish()
	if _, err := r.ResumeTo(120); !errors.Is(err, ErrObservedSourceUnsettled) {
		t.Fatalf("sealed: %v", err)
	}
	busy := &observedUploadReader{ctx: context.Background(), body: body, size: 200, remaining: 200, active: true}
	if _, err := busy.ResumeTo(120); !errors.Is(err, ErrObservedSourceUnsettled) || !busy.overlap {
		t.Fatalf("busy: %v overlap=%v", err, busy.overlap)
	}
	// Sealed WHILE the body resumes: the late call owns Close.
	var sealing *observedUploadReader
	racing := &sealingBody{resumableFixtureBody: &resumableFixtureBody{provenFixtureBody: bytesBody(content)(1), checkpoint: 100}}
	sealing = &observedUploadReader{ctx: context.Background(), cancel: func() {}, body: racing, size: 200, remaining: 200}
	racing.onResume = func() { sealing.finish() }
	if _, err := sealing.ResumeTo(120); !errors.Is(err, ErrObservedSourceUnsettled) || !racing.closed {
		t.Fatalf("sealed mid-resume: err=%v closed=%v", err, racing.closed)
	}
}

type sealingBody struct {
	*resumableFixtureBody
	onResume func()
}

func (b *sealingBody) ResumeTo(ctx context.Context, offset int64) (int64, error) {
	b.onResume()
	return b.resumableFixtureBody.ResumeTo(ctx, offset)
}
