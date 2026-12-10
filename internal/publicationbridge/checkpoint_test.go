package publicationbridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// memCheckpoints is an in-memory CheckpointStore; keep=true ignores Forget,
// failSave/failLatest/failForget make the calls fail.
type memCheckpoints struct {
	mu                               sync.Mutex
	cps                              []publicationpieces.Checkpoint
	keep                             bool
	saves, forgets                   int
	failSave, failLatest, failForget error
}

func (m *memCheckpoints) Save(_ context.Context, _ publicationintent.OriginIdentity, cp publicationpieces.Checkpoint) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.saves++
	if m.failSave != nil {
		return m.failSave
	}
	m.cps = append(m.cps, cp)
	return nil
}

func (m *memCheckpoints) Latest(_ context.Context, _ publicationintent.OriginIdentity, atMost int64) (publicationpieces.Checkpoint, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failLatest != nil {
		return publicationpieces.Checkpoint{}, false, m.failLatest
	}
	var best publicationpieces.Checkpoint
	for _, cp := range m.cps {
		if cp.Offset <= atMost && cp.Offset > best.Offset {
			best = cp
		}
	}
	return best, best.Offset > 0, nil
}

func (m *memCheckpoints) Forget(context.Context, publicationintent.OriginIdentity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.forgets++
	if m.failForget != nil {
		return m.failForget
	}
	if !m.keep {
		m.cps = nil
	}
	return nil
}

// ackProvider resumes at `ack`: it asks the body to resume, discards up to
// ack and keeps the content's prefix plus what it then read.
type ackProvider struct {
	ack     int64
	content []byte
	jumped  int64
	read    int64
	stored  []byte
}

func (p *ackProvider) Capabilities(context.Context, string) (publicationintent.Capabilities, error) {
	return publicationintent.Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, nil
}
func (p *ackProvider) LookupByIdempotencyKey(context.Context, string, string, string) (publicationintent.RemoteObject, bool, error) {
	return publicationintent.RemoteObject{}, false, nil
}
func (p *ackProvider) Lookup(context.Context, string, string) (publicationverify.Metadata, error) {
	return publicationverify.Metadata{}, publicationverify.ErrIdentityMismatch
}
func (p *ackProvider) OpenVersion(context.Context, string, string, string) (io.ReadCloser, error) {
	return nil, publicationverify.ErrIdentityMismatch
}
func (p *ackProvider) Upload(_ context.Context, account, _, _ string, _ int64, body io.Reader) (publicationintent.RemoteObject, error) {
	jumped, err := body.(publicationintent.ResumableReader).ResumeTo(p.ack)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.jumped = jumped
	n, err := io.CopyN(io.Discard, body, p.ack-jumped)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	rest, err := io.ReadAll(body)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.read = n + int64(len(rest))
	p.stored = append(append([]byte(nil), p.content[:p.ack]...), rest...)
	return publicationintent.RemoteObject{AccountID: account, ObjectID: "obj", Version: "rev"}, nil
}

// TestStagedBodyCheckpointsAndResumesThroughTheStore: a first pass records
// checkpoints (spaced by CheckpointEvery) and, complete, forgets them; with
// the checkpoints kept, an upload the provider resumes at an acknowledged
// offset starts from the latest one at or before it — reading only the rest —
// and still observes the whole file's digest.
func TestStagedBodyCheckpointsAndResumesThroughTheStore(t *testing.T) {
	fx := buildFixture(t, 4)
	store := &memCheckpoints{keep: true}
	s := fx.stager(t, func(c *Config) { c.Checkpoints, c.CheckpointEvery = store, pieceLen })
	if _, err := publicationintent.ObservePass(withTimeout(t), s, fx.request(1), nil); err != nil {
		t.Fatalf("ObservePass: %v", err)
	}
	size := int64(len(fx.files[1]))
	if store.saves == 0 || store.forgets != 1 {
		t.Fatalf("saves=%d forgets=%d, want checkpoints along the pass and one Forget once complete", store.saves, store.forgets)
	}
	for i, cp := range store.cps {
		if i > 0 && cp.Offset-store.cps[i-1].Offset < pieceLen {
			t.Fatalf("checkpoints %d and %d closer than CheckpointEvery", store.cps[i-1].Offset, cp.Offset)
		}
	}
	ack := store.cps[len(store.cps)-1].Offset + 1000
	if ack >= size {
		t.Fatalf("fixture too small: ack %d size %d", ack, size)
	}
	provider := &ackProvider{ack: ack, content: fx.files[1]}
	obs, err := publicationintent.UploadObserved(withTimeout(t), provider, s, fx.request(1), nil, 0)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	wantJump := store.cps[len(store.cps)-1].Offset
	if provider.jumped != wantJump || provider.read != size-wantJump {
		t.Fatalf("jumped=%d read=%d, want a jump to %d and only the rest read", provider.jumped, provider.read, wantJump)
	}
	if !bytes.Equal(provider.stored, fx.files[1]) || obs.Pass().SHA256() != fx.sha(1) {
		t.Fatalf("stored %d bytes, digest %s; want the file and its digest", len(provider.stored), obs.Pass().SHA256())
	}
}

// TestStagedBodyCheckpointFailuresOnlyCostTheOptimization: a store that
// fails every call — or a checkpoint the pass refuses — leaves the upload
// re-reading the prefix, and it still completes with the file's digest.
func TestStagedBodyCheckpointFailuresOnlyCostTheOptimization(t *testing.T) {
	fx := buildFixture(t, 5)
	boom := errors.New("store down")
	size := int64(len(fx.files[1]))
	cases := map[string]*memCheckpoints{
		"store down": {failSave: boom, failLatest: boom, failForget: boom},
		"empty":      {},
		"refused":    {cps: []publicationpieces.Checkpoint{{Offset: 10, State: []byte("not a sha256 state")}}},
	}
	for name, store := range cases {
		s := fx.stager(t, func(c *Config) { c.Checkpoints, c.CheckpointEvery = store, pieceLen })
		provider := &ackProvider{ack: 1000, content: fx.files[1]}
		obs, err := publicationintent.UploadObserved(withTimeout(t), provider, s, fx.request(1), nil, 0)
		if err != nil {
			t.Fatalf("%s: UploadObserved: %v", name, err)
		}
		if provider.jumped != 0 || provider.read != size || obs.Pass().SHA256() != fx.sha(1) {
			t.Fatalf("%s: jumped=%d read=%d digest=%s", name, provider.jumped, provider.read, obs.Pass().SHA256())
		}
	}
	// Without a store, ResumeTo resumes nothing.
	s := fx.stager(t, nil)
	provider := &ackProvider{ack: 1000, content: fx.files[1]}
	if _, err := publicationintent.UploadObserved(withTimeout(t), provider, s, fx.request(1), nil, 0); err != nil || provider.jumped != 0 {
		t.Fatalf("no store: err=%v jumped=%d", err, provider.jumped)
	}
	var nilCtx context.Context
	if n, err := (&stagedBody{ckpt: &memCheckpoints{}}).ResumeTo(nilCtx, 10); n != 0 || err != nil {
		t.Fatalf("nil ctx: %d, %v", n, err)
	}
}
