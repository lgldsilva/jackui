package publicationdrive

import (
	"context"
	"errors"
	"io"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// revisionBody is the raw pinned revision. Decryption replaces this wrapper
// with a plaintext reader; a plain destination must match the original size.
type revisionBody struct {
	io.ReadCloser
	size int64
}

// maxReopens is how many times in a row a body is opened again without a
// single byte coming through.
const maxReopens = 3

// ResumingReader reads a published object of known size for a person, who may
// pause for longer than Drive keeps a connection: a body that ends early is
// opened again where it stopped. Authorize is asked before every read, so a
// revoked grant ends the transfer.
type ResumingReader struct {
	Ctx       context.Context
	Size      int64
	Authorize func(ctx context.Context) error
	Open      func(ctx context.Context, offset int64) (io.ReadCloser, error)

	pos  int64
	body io.ReadCloser
	err  error
}

// Err is what ended the reading before the end of the object, if anything.
func (r *ResumingReader) Err() error { return r.err }

// Seek moves the next read; the body is opened by Start or that read.
func (r *ResumingReader) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += r.pos
	case io.SeekEnd:
		offset += r.Size
	}
	if offset < 0 {
		return 0, errors.New("publicationdrive: negative position")
	}
	if offset != r.pos {
		_ = r.Close()
	}
	r.pos = offset
	return offset, nil
}

// Start opens the body at the current position, so that a refusal is known
// before anything is answered.
func (r *ResumingReader) Start() error {
	if err := r.Authorize(r.Ctx); err != nil || r.body != nil || r.pos >= r.Size {
		return err
	}
	body, err := r.Open(r.Ctx, r.pos)
	if raw, ok := body.(*revisionBody); ok && raw.size != r.Size {
		_ = raw.Close()
		return drivecrypt.ErrCorrupt
	}
	r.body = body
	return err
}

func (r *ResumingReader) Read(p []byte) (int, error) {
	n, err := r.read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (r *ResumingReader) read(p []byte) (int, error) {
	if r.pos >= r.Size {
		return 0, io.EOF
	}
	if left := r.Size - r.pos; int64(len(p)) > left {
		p = p[:left]
	}
	var err error
	for range maxReopens + 1 {
		if err = r.Start(); err == nil {
			var n int
			n, err = r.body.Read(p)
			r.pos += int64(n)
			if err != nil {
				_ = r.Close()
			}
			if n > 0 || err == nil {
				return n, nil // the next read opens it again
			}
		}
		if !worthReopening(r.Ctx, err) {
			return 0, err
		}
	}
	if errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return 0, err
}

// Close ends the open body; the reader can still be used.
func (r *ResumingReader) Close() error {
	if r.body == nil {
		return nil
	}
	err := r.body.Close()
	r.body = nil
	return err
}

// worthReopening: a refusal, corruption or a throttle will not change by
// asking again right away.
func worthReopening(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	for _, final := range []error{publicationintent.ErrAuthorizationRefused, publicationintent.ErrAccountMismatch,
		drivecrypt.ErrCorrupt, drivecrypt.ErrNotEncrypted, ErrCryptKeyMissing, errRangeIgnored, ErrDestinationUnknown, ErrUnsupported} {
		if errors.Is(err, final) {
			return false
		}
	}
	_, throttled := ThrottleOf(err)
	return !throttled
}
