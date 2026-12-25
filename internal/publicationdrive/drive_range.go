package publicationdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
)

// maxDiscard bounds what is read and dropped to reach an offset when Drive
// ignores the range and sends the whole object.
var maxDiscard int64 = 1 << 30

var errRangeIgnored = errors.New("drive ignored the requested range")

// openMedia opens the content at u from offset on.
func (p *Provider) openMedia(ctx context.Context, c *http.Client, u string, offset int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return nil, err
	}
	if err := reachOffset(resp, offset); err != nil {
		_ = resp.Body.Close()
		return nil, err
	}
	return resp.Body, nil
}

// reachOffset leaves resp.Body at offset, or fails.
func reachOffset(resp *http.Response, offset int64) error {
	switch {
	case resp.StatusCode == http.StatusOK && offset == 0:
		return nil
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		if !strings.HasPrefix(resp.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", offset)) {
			return errors.New("drive answered another range")
		}
		return nil
	case resp.StatusCode != http.StatusOK:
		return httpStatus(resp)
	}
	slog.Warn("drive ignored a range request", "offset", offset)
	if offset > maxDiscard {
		return errRangeIgnored
	}
	_, err := io.CopyN(io.Discard, resp.Body, offset)
	return err
}

// rangeOpener is a provider that reads an object from an offset.
type rangeOpener interface {
	OpenVersionAt(ctx context.Context, account, objectID, version string, offset int64) (io.ReadCloser, error)
}

// Published names one uploaded object and the destination it went to.
type Published struct {
	Account, Destination, ObjectID, Version string
}

// OpenPlainAt opens an object's plaintext from offset on, for a person to
// keep. The destination tells whether it is encrypted; on a node without the
// password that is ErrCryptKeyMissing, never the ciphertext.
func (p *CryptProvider) OpenPlainAt(ctx context.Context, o Published, offset int64) (io.ReadCloser, error) {
	inner, ok := p.UploadProvider.(rangeOpener)
	if !ok || offset < 0 {
		return nil, ErrUnsupported
	}
	encrypted, err := p.Encrypted(ctx, o.Account, o.Destination)
	if err != nil {
		return nil, err
	}
	open := func(at int64) (io.ReadCloser, error) {
		return inner.OpenVersionAt(ctx, o.Account, o.ObjectID, o.Version, at)
	}
	switch {
	case !encrypted:
		return open(offset)
	case p.Cipher == nil:
		return nil, ErrCryptKeyMissing
	}
	return p.openDecrypted(open, offset)
}

func (p *CryptProvider) openDecrypted(open func(int64) (io.ReadCloser, error), offset int64) (io.ReadCloser, error) {
	rc, err := open(0)
	if err != nil {
		return nil, err
	}
	head := make([]byte, drivecrypt.HeaderSize)
	if _, err := io.ReadFull(rc, head); err != nil {
		_ = rc.Close()
		return nil, err
	}
	// Past the first block, the header's request is over: open where it starts.
	if at := drivecrypt.CipherOffset(offset); at > int64(drivecrypt.HeaderSize) {
		_ = rc.Close()
		if rc, err = open(at); err != nil {
			return nil, err
		}
	}
	plain, err := p.Cipher.DecryptReaderAt(head, rc, offset)
	if err != nil {
		_ = rc.Close()
		return nil, err
	}
	return readCloser{plain, rc}, nil
}
