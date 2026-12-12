package publicationdrive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// ErrCryptKeyMissing: the destination is encrypted but this node has no
// JACKUI_PUBLICATION_CRYPT_PASSWORD, so it must not upload there in the clear.
var ErrCryptKeyMissing = errors.New("drive destination is encrypted but this node has no crypt password")

// cryptMagic opens every rclone crypt file.
const cryptMagic = "RCLONE\x00\x00"

// CryptProvider wraps the Drive provider so uploads to an encrypted
// destination are stored in rclone's crypt format: the object name, its
// pack folder path and its contents. The rest of the publication pipeline
// keeps working on plaintext: sizes and the SHA-256 readback are of the
// decrypted bytes, so verification still proves the file the user asked for.
//
// Readback does not know the destination, so it recognises an encrypted
// object by the rclone header. Only with a Cipher configured: a node without
// the password reads objects as they are (an encrypted object then fails its
// size check, closed).
type CryptProvider struct {
	publicationintent.UploadProvider
	Cipher    *drivecrypt.Cipher
	Encrypted func(ctx context.Context, account, destination string) (bool, error)
}

func (p *CryptProvider) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	enc, err := p.Encrypted(ctx, account, destination)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if !enc {
		return p.UploadProvider.Upload(ctx, account, destination, key, size, body)
	}
	if p.Cipher == nil {
		return publicationintent.RemoteObject{}, ErrCryptKeyMissing
	}
	name := publicationintent.DisplayNameFrom(ctx)
	if !publicationintent.ValidDisplayName(name) {
		name = key // the same fallback the Drive provider uses
	}
	ctx = publicationintent.WithDisplayName(ctx, p.Cipher.EncryptName(name))
	if dir := publicationintent.RemoteDirFrom(ctx); dir != "" {
		ctx = publicationintent.WithRemoteDir(ctx, p.Cipher.EncryptPath(dir))
	}
	nonce := drivecrypt.DeriveNonce(p.Cipher, account+"\x00"+destination+"\x00"+key)
	encrypted := p.Cipher.EncryptReader(body, nonce, size)
	return p.UploadProvider.Upload(ctx, account, destination, key, drivecrypt.EncryptedSize(size), encrypted)
}

// Lookup reports the plaintext size of an encrypted object.
func (p *CryptProvider) Lookup(ctx context.Context, account, objectID string) (publicationverify.Metadata, error) {
	md, err := p.UploadProvider.Lookup(ctx, account, objectID)
	if err != nil || p.Cipher == nil {
		return md, err
	}
	enc, err := p.isEncrypted(ctx, account, objectID, md.Version)
	if err != nil {
		return publicationverify.Metadata{}, err
	}
	if enc {
		if md.Size = drivecrypt.DecryptedSize(md.Size); md.Size < 0 {
			return publicationverify.Metadata{}, drivecrypt.ErrCorrupt
		}
	}
	return md, nil
}

// OpenVersion serves an encrypted object's plaintext.
func (p *CryptProvider) OpenVersion(ctx context.Context, account, objectID, version string) (io.ReadCloser, error) {
	rc, err := p.UploadProvider.OpenVersion(ctx, account, objectID, version)
	if err != nil || p.Cipher == nil {
		return rc, err
	}
	head, err := readHead(rc)
	if err != nil {
		rc.Close()
		return nil, err
	}
	whole := io.MultiReader(bytes.NewReader(head), rc)
	if string(head) != cryptMagic {
		return readCloser{whole, rc}, nil
	}
	return readCloser{corruptIsMismatch{p.Cipher.DecryptReader(whole)}, rc}, nil
}

// corruptIsMismatch reports a block that fails authentication as a digest
// mismatch: the pinned revision is immutable, so re-downloading it would
// only fail again (the readback treats ErrDigestMismatch as terminal).
type corruptIsMismatch struct{ r io.Reader }

func (c corruptIsMismatch) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if errors.Is(err, drivecrypt.ErrCorrupt) {
		err = fmt.Errorf("%w: %w", publicationverify.ErrDigestMismatch, err)
	}
	return n, err
}

func (p *CryptProvider) isEncrypted(ctx context.Context, account, objectID, version string) (bool, error) {
	rc, err := p.UploadProvider.OpenVersion(ctx, account, objectID, version)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	head, err := readHead(rc)
	return string(head) == cryptMagic, err
}

// readHead reads up to the magic's length (less for a shorter object).
func readHead(r io.Reader) ([]byte, error) {
	head := make([]byte, len(cryptMagic))
	n, err := io.ReadFull(r, head)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return head[:n], err
}

type readCloser struct {
	io.Reader
	io.Closer
}
