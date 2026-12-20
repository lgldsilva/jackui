package publicationbridge

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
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

var errBridgeOutputLimit = errors.New("publicationbridge test: reader exceeded expected byte limit")

func readBoundedTest(r io.Reader, maxBytes int64) ([]byte, error) {
	const maxZeroReads = 16
	out := make([]byte, 0)
	buf := make([]byte, 32*1024)
	zeroReads := 0
	for {
		n, err := r.Read(buf)
		if n > 0 {
			zeroReads = 0
			if int64(len(out))+int64(n) > maxBytes {
				return out, errBridgeOutputLimit
			}
			out = append(out, buf[:n]...)
		} else if err == nil {
			zeroReads++
			if zeroReads >= maxZeroReads {
				return out, io.ErrNoProgress
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return out, nil
			}
			return out, err
		}
	}
}

func (p *ackProvider) Upload(_ context.Context, account, _, _ string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	jumped, err := body.(publicationintent.ResumableReader).ResumeTo(p.ack)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.jumped = jumped
	n, err := io.CopyN(io.Discard, body, p.ack-jumped)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	rest, err := readBoundedTest(body, size-p.ack)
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

// encryptedAckProvider wraps the upload body in drivecrypt.EncryptReader (the
// same composition as publicationdrive.CryptProvider) and resumes at a Drive
// ciphertext offset ack, proving that block-aligned checkpoints skip the prefix
// end-to-end without re-reading it.
type encryptedAckProvider struct {
	cipher     *drivecrypt.Cipher
	nonce      drivecrypt.Nonce
	cipherAck  int64
	fullCipher []byte
	jumped     int64
	read       int64
	stored     []byte
}

func (p *encryptedAckProvider) Capabilities(context.Context, string) (publicationintent.Capabilities, error) {
	return publicationintent.Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, nil
}
func (p *encryptedAckProvider) LookupByIdempotencyKey(context.Context, string, string, string) (publicationintent.RemoteObject, bool, error) {
	return publicationintent.RemoteObject{}, false, nil
}
func (p *encryptedAckProvider) Lookup(context.Context, string, string) (publicationverify.Metadata, error) {
	return publicationverify.Metadata{}, publicationverify.ErrIdentityMismatch
}
func (p *encryptedAckProvider) OpenVersion(context.Context, string, string, string) (io.ReadCloser, error) {
	return nil, publicationverify.ErrIdentityMismatch
}
func (p *encryptedAckProvider) Upload(_ context.Context, account, _, _ string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	enc := p.cipher.EncryptReader(body, p.nonce, size)
	jumped, err := enc.(publicationintent.ResumableReader).ResumeTo(p.cipherAck)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.jumped = jumped
	n, err := io.CopyN(io.Discard, enc, p.cipherAck-jumped)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	rest, err := readBoundedTest(enc, drivecrypt.EncryptedSize(size)-p.cipherAck)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	p.read = n + int64(len(rest))
	p.stored = append(append([]byte(nil), p.fullCipher[:p.cipherAck]...), rest...)
	return publicationintent.RemoteObject{AccountID: account, ObjectID: "obj", Version: "rev"}, nil
}

// TestStagedBodyCheckpointAlignSavesAlignedAndResumesEncrypted verifies #405
// end-to-end: with CheckpointAlign = drivecrypt.BlockSize, every saved
// checkpoint is a multiple of 64 KiB even on a multi-file torrent whose file
// crosses piece boundaries, and an interrupted encrypted upload jumps straight
// to the latest sealed block without re-reading the prefix.
func TestStagedBodyCheckpointAlignSavesAlignedAndResumesEncrypted(t *testing.T) {
	fx := buildFixture(t, 4)
	store := &memCheckpoints{keep: true}
	s := fx.stager(t, func(c *Config) {
		c.Checkpoints = store
		c.CheckpointEvery = drivecrypt.BlockSize
		c.CheckpointAlign = drivecrypt.BlockSize
	})
	if _, err := publicationintent.ObservePass(withTimeout(t), s, fx.request(1), nil); err != nil {
		t.Fatalf("ObservePass: %v", err)
	}
	if len(store.cps) < 2 {
		t.Fatalf("saved %d checkpoints, want >= 2", len(store.cps))
	}
	for _, cp := range store.cps {
		if cp.Offset%drivecrypt.BlockSize != 0 {
			t.Fatalf("checkpoint offset %d is not aligned to %d", cp.Offset, drivecrypt.BlockSize)
		}
	}

	cipher, err := drivecrypt.New("test-password", "test-salt")
	if err != nil {
		t.Fatalf("drivecrypt.New: %v", err)
	}
	nonce := drivecrypt.DeriveNonce(cipher, "acc\x00dest\x00key")
	fullCipher, err := readBoundedTest(cipher.EncryptReader(bytes.NewReader(fx.files[1]), nonce, int64(len(fx.files[1]))), drivecrypt.EncryptedSize(int64(len(fx.files[1]))))
	if err != nil {
		t.Fatalf("encrypt fixture: %v", err)
	}

	lastPlain := store.cps[len(store.cps)-1].Offset
	wantCipherJump := drivecrypt.EncryptedSize(lastPlain)
	cipherAck := wantCipherJump + 500
	if cipherAck >= int64(len(fullCipher)) {
		t.Fatalf("fixture too small: cipherAck=%d full=%d", cipherAck, len(fullCipher))
	}
	provider := &encryptedAckProvider{cipher: cipher, nonce: nonce, cipherAck: cipherAck, fullCipher: fullCipher}
	obs, err := publicationintent.UploadObserved(withTimeout(t), provider, s, fx.request(1), nil, 0)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	if provider.jumped != wantCipherJump {
		t.Fatalf("jumped=%d, want %d (plain checkpoint %d)", provider.jumped, wantCipherJump, lastPlain)
	}
	if provider.read != int64(len(fullCipher))-wantCipherJump {
		t.Fatalf("read=%d, want %d", provider.read, int64(len(fullCipher))-wantCipherJump)
	}
	decrypted, err := readBoundedTest(cipher.DecryptReader(bytes.NewReader(provider.stored)), int64(len(fx.files[1])))
	if err != nil {
		t.Fatalf("DecryptReader: %v", err)
	}
	if !bytes.Equal(decrypted, fx.files[1]) || obs.Pass().SHA256() != fx.sha(1) {
		t.Fatalf("decrypted len=%d digest=%s; want exact match", len(decrypted), obs.Pass().SHA256())
	}
}

// TestStagedBodyCheckpointAlignIgnoresUnalignedStoredCheckpoint ensures a
// legacy unaligned checkpoint stored before #405 never breaks an aligned resume
// (it falls back cleanly to byte zero instead of triggering ErrUnalignedResume).
func TestStagedBodyCheckpointAlignIgnoresUnalignedStoredCheckpoint(t *testing.T) {
	fx := buildFixture(t, 4)
	store := &memCheckpoints{
		keep: true,
		cps:  []publicationpieces.Checkpoint{{Offset: 1000, State: []byte("legacy")}},
	}
	s := fx.stager(t, func(c *Config) {
		c.Checkpoints = store
		c.CheckpointEvery = pieceLen
		c.CheckpointAlign = drivecrypt.BlockSize
	})
	provider := &ackProvider{ack: 2000, content: fx.files[1]}
	obs, err := publicationintent.UploadObserved(withTimeout(t), provider, s, fx.request(1), nil, 0)
	if err != nil {
		t.Fatalf("UploadObserved: %v", err)
	}
	if provider.jumped != 0 || obs.Pass().SHA256() != fx.sha(1) {
		t.Fatalf("jumped=%d digest=%s, want safe fallback to byte 0", provider.jumped, obs.Pass().SHA256())
	}
}

func TestCheckpointCapAdvancesWhenAlreadyPastTarget(t *testing.T) {
	b := &stagedBody{every: 100, align: 64, lastSaved: 0, delivered: 130}
	// minOff=100 -> initial target=128 <= delivered=130 -> next multiple is 192 (rem=62).
	if got := b.checkpointCap(100); got != 62 {
		t.Fatalf("checkpointCap(100)=%d, want 62", got)
	}
	if got := b.checkpointCap(10); got != 10 {
		t.Fatalf("checkpointCap(10)=%d, want 10", got)
	}
}
