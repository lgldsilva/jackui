package publicationintent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

var (
	// ErrIncompleteStream: a streaming body delivered a number of bytes other
	// than the manifest size. The delivered bytes cannot be proven to be the
	// manifest content, so this is treated like a source mismatch.
	ErrIncompleteStream = errors.New("streaming body did not deliver exactly the manifest size")
	// ErrStreamSource: the streaming source itself failed (peers absent, read
	// stall, cache read error). The wrapped error is the source's own reason;
	// nothing is claimed about the remote object.
	ErrStreamSource = errors.New("streaming source failed")
	// ErrCompletionReconciled: Upload returned WITHOUT reading the body because
	// the provider found the operation already complete (a lost final
	// acknowledgement) and proved identity, size and a pinned revision. This is
	// not an upload of this pass and not a disagreement either: the remote
	// object is only accepted after the exact pinned version is read back.
	// Without a pinned version the result is inconclusive and the intent stays
	// resumable; the current head is never adopted in its place.
	ErrCompletionReconciled = errors.New("provider reconciled an already complete upload; the body was not read and the remote version is unproven until read back")
)

// DefaultStreamRestarts bounds how many times a streaming body is restarted
// from byte zero after the provider lost its session (RestartRequired). Each
// restart re-reads the prefix from the bounded cache or from peers, so the
// number must stay small; a session that keeps expiring is a failure, not a
// loop.
const DefaultStreamRestarts = 3

// StreamingBody is one sequential pass over a source that cannot be copied
// into a private snapshot before upload (a torrent read through a bounded
// cache). The pass starts at byte zero and is never rewound: a restart is a
// new body. Unlike a validated snapshot, agreement with the manifest is only
// known after the pass, which is why Verify exists.
type StreamingBody interface {
	io.ReadCloser
	// Verify reports whether the bytes delivered by this pass agree with the
	// manifest size and digest: nil when they agree, ErrSourceMismatch for a
	// proven disagreement, ErrIncompleteStream when the pass has not delivered
	// exactly size bytes.
	Verify(size int64, digest string) error
}

// sourceErrorer is implemented by streaming bodies whose own failure is more
// precise than the provider's transport error (the provider only sees a body
// that stopped producing bytes).
type sourceErrorer interface {
	SourceError() error
}

// StreamingStager supplies upload bodies read sequentially from a source that
// must not be staged in full. It is an alternative to Stager for intents whose
// source is larger than the local staging budget; the executor uses it only
// when explicitly configured. Implementations bind the node/path/asset/version
// tuple to one immutable source and reject any other binding.
type StreamingStager interface {
	OpenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (StreamingBody, error)
}

// StreamRequest names one file of one intent to upload through a streaming body.
type StreamRequest struct {
	NodeID        string
	SourcePath    string
	AssetID       string
	AssetVersion  string
	AccountID     string
	DestinationID string
	Key           string
	Size          int64
	Digest        string
}

// StreamUpload uploads one streaming body through provider.Upload with a
// bounded number of restarts from byte zero. Every attempt opens a fresh body
// (the previous one is closed) and lets the provider consume at most Size
// bytes. wrap, when non-nil, wraps each body before the provider reads it
// (the executor uses it to re-check authorization per read).
//
// The result is accepted only when the body's own pass agrees with the
// manifest: a proven disagreement returns the remote object together with an
// error wrapping ErrSourceMismatch, so the caller can journal what exists
// remotely before marking the intent terminal. A body that failed on its own
// (peers absent, stall) returns an error wrapping ErrStreamSource with the
// source's reason instead of the provider's sanitized transport error. A
// failed Close is never discarded: it is returned (wrapped, with the remote
// object) even when the upload succeeded and the pass was verified, so an
// ErrUnauthorized from Close reaches errors.Is instead of a nil error. When
// the pass DISAGREED with the manifest, a Close refused with ErrUnauthorized,
// or canceled / past its deadline (context.Canceled, context.DeadlineExceeded),
// outranks the content verdict (that sentinel alone, no remote identity), while
// a generic close failure never replaces it.
//
// A provider that reports ErrCompletionReconciled did not read the body, so
// there is no pass to agree or disagree: the remote object is returned with
// the provider's error unchanged (never as ErrIncompleteStream).
func StreamUpload(ctx context.Context, provider UploadProvider, stager StreamingStager, req StreamRequest, wrap func(io.Reader) io.Reader, maxRestarts int) (RemoteObject, error) {
	if ctx == nil || provider == nil || stager == nil || req.AccountID == "" || req.DestinationID == "" || req.Key == "" || req.Size < 0 || strings.TrimSpace(req.Digest) == "" {
		return RemoteObject{}, ErrInvalid
	}
	if maxRestarts < 0 {
		maxRestarts = 0
	}
	u := streamUploader{ctx: ctx, provider: provider, stager: stager, req: req, wrap: wrap}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return RemoteObject{}, err
		}
		remote, retry, err := u.attempt(attempt < maxRestarts)
		if !retry {
			return remote, err
		}
	}
}

// streamUploader carries the arguments StreamUpload shares across attempts.
type streamUploader struct {
	ctx      context.Context
	provider UploadProvider
	stager   StreamingStager
	req      StreamRequest
	wrap     func(io.Reader) io.Reader
}

// attempt runs one upload from a fresh body. retry=true asks StreamUpload for
// another attempt from byte zero; mayRestart says whether the budget allows it.
func (u streamUploader) attempt(mayRestart bool) (RemoteObject, bool, error) {
	req := u.req
	body, err := u.stager.OpenBody(u.ctx, req.NodeID, req.SourcePath, req.AssetID, req.AssetVersion)
	if err != nil {
		return RemoteObject{}, false, err
	}
	if body == nil {
		return RemoteObject{}, false, ErrInvalid
	}
	var reader io.Reader = body
	if u.wrap != nil {
		reader = u.wrap(body)
	}
	remote, uploadErr := u.provider.Upload(u.ctx, req.AccountID, req.DestinationID, req.Key, req.Size, io.LimitReader(reader, req.Size))
	closeErr := body.Close()
	if errors.Is(uploadErr, ErrCompletionReconciled) {
		// Explicitly not a pass over the source: Verify is not consulted and
		// the body (unread) is already closed. The caller decides whether the
		// evidence suffices; the stream adds nothing to it. A failed Close is
		// kept in the tree WITH the marker: the result is then not a
		// marker-only reconciliation, and a Close refused with ErrUnauthorized
		// stays visible to errors.Is.
		if closeErr != nil {
			uploadErr = errors.Join(uploadErr, closeErr)
		}
		return remote, false, uploadErr
	}
	if uploadErr == nil {
		remote, err := judgeStreamPass(body, req, remote, closeErr)
		return remote, false, err
	}
	return failedStreamAttempt(u.ctx, body, uploadErr, closeErr, mayRestart)
}

// judgeStreamPass decides an attempt the provider answered with success by
// the body's own pass.
func judgeStreamPass(body StreamingBody, req StreamRequest, remote RemoteObject, closeErr error) (RemoteObject, error) {
	verifyErr := body.Verify(req.Size, req.Digest)
	if verifyErr == nil {
		// The pass agreed with the manifest, but a failed Close is still a
		// failure of this attempt and is returned WITH the remote object:
		// never a bare nil, which would let the caller commit RemoteCreated
		// on an attempt that ended in an authorization refusal (or any
		// other close failure). The verified bytes are already remote and
		// the provider's idempotency key lets the next attempt resume.
		if closeErr != nil {
			return remote, fmt.Errorf("streaming body closed with a failure after a verified pass: %w", closeErr)
		}
		return remote, nil
	}
	// The pass disagreed with the manifest (or could not be judged).
	if err := closeOutranksVerdict(closeErr); err != nil {
		return RemoteObject{}, err
	}
	switch {
	case errors.Is(verifyErr, ErrSourceMismatch):
		return remote, fmt.Errorf("%w: streamed bytes disagree with the manifest; remote object %q is left for reconciliation", ErrSourceMismatch, remote.ObjectID)
	case errors.Is(verifyErr, ErrIncompleteStream):
		return remote, fmt.Errorf("%w (%d bytes): remote object %q is left for reconciliation", ErrIncompleteStream, req.Size, remote.ObjectID)
	default:
		return remote, verifyErr
	}
}

// closeOutranksVerdict returns the sentinel of a Close that refused
// authorization, or that was canceled / hit its deadline: it outranks the
// content verdict — exactly the set publishStream treats as resumable: the
// result carries that sentinel ALONE, no remote identity is handed back and
// nothing is journaled — the intent stays resumable and the next attempt
// re-judges the pass. The close error's own text is not echoed.
// Authorization has the highest priority. A GENERIC close failure is none of
// these and never replaces the content verdict (nil): it is dropped so the
// reason the caller persists stays the content verdict, without close
// details.
func closeOutranksVerdict(closeErr error) error {
	switch {
	case errors.Is(closeErr, ErrUnauthorized):
		return fmt.Errorf("%w: streaming body refused to close after the pass", ErrUnauthorized)
	case errors.Is(closeErr, context.Canceled):
		return fmt.Errorf("%w: streaming body was canceled while closing after the pass", context.Canceled)
	case errors.Is(closeErr, context.DeadlineExceeded):
		return fmt.Errorf("%w: streaming body exceeded its deadline while closing after the pass", context.DeadlineExceeded)
	}
	return nil
}

// failedStreamAttempt classifies an attempt the provider failed: a restart
// from byte zero (retry=true) or the attempt's error.
func failedStreamAttempt(ctx context.Context, body StreamingBody, uploadErr, closeErr error, mayRestart bool) (RemoteObject, bool, error) {
	// The source's own verdicts are known before the restart decision and
	// they VETO it, never authorize it — the same contract as
	// uploadObservedAttempt: a provider error that satisfies RestartRequired
	// only because a close failure was joined to it (or a source error that
	// itself implements the interface) must not turn an attempt whose source
	// or close failed into another pass over the same bytes, when the remote
	// result of THIS one is uncertain.
	var srcErr error
	if src, ok := body.(sourceErrorer); ok {
		srcErr = src.SourceError()
	}
	if closeErr != nil && ctx.Err() == nil {
		// The pass ended abnormally; keep both the provider error and the
		// close failure as causes, so neither is hidden from errors.Is/As.
		uploadErr = errors.Join(uploadErr, closeErr)
	}
	var restart RestartRequired
	if mayRestart && srcErr == nil && closeErr == nil &&
		errors.As(uploadErr, &restart) && restart.RestartFromSource() && ctx.Err() == nil && !errors.Is(uploadErr, ErrUnauthorized) {
		return RemoteObject{}, true, nil
	}
	if srcErr != nil && !errors.Is(uploadErr, ErrUnauthorized) {
		return RemoteObject{}, false, fmt.Errorf("%w: %w", ErrStreamSource, srcErr)
	}
	return RemoteObject{}, false, uploadErr
}
