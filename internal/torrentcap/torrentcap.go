// Package torrentcap holds the single size bound every .torrent entry point
// shares (upload, favorites import, URL fetches, Transmission-RPC), so a file
// one path accepts is never refused by another.
package torrentcap

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

// MaxBytes bounds a .torrent document. Real torrents grow with the piece
// count (20 bytes of SHA-1 per piece): a 16 MiB cap already refused real
// multi-TB packs. It stays bounded because parsing holds the document about
// three times over (raw bytes, the decoded pieces string, InfoBytes), and the
// upload route is guest-reachable.
const MaxBytes int64 = 64 << 20

// MultipartSlack is the room a multipart upload of a MaxBytes file needs on
// top of it (boundary, part headers, other small fields).
const MultipartSlack int64 = 1 << 20

// MaxMultipartBytes bounds a multipart request carrying one .torrent file.
const MaxMultipartBytes = MaxBytes + MultipartSlack

// MaxBase64Bytes is the encoded length of a MaxBytes document, for bodies
// that carry the .torrent as base64 (Transmission-RPC torrent-add metainfo).
var MaxBase64Bytes = int64(base64.StdEncoding.EncodedLen(int(MaxBytes)))

// TooLargeMessage is the client-facing refusal. It starts with the historical
// "torrent file too large" (kept for anything matching on it) and names the
// limit so the user knows what was refused.
var TooLargeMessage = fmt.Sprintf("torrent file too large (max %d MiB)", MaxBytes>>20)

// ErrTooLarge reports a document above MaxBytes.
var ErrTooLarge = errors.New(TooLargeMessage)

// ReadAll reads a whole .torrent document from r, refusing (ErrTooLarge) one
// above MaxBytes instead of silently truncating it.
func ReadAll(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Load reads and parses a .torrent from r within MaxBytes (the parse goes
// through the large-parse gate, see Parse). A document over the cap fails with
// ErrTooLarge, never with a parse error on its truncation.
func Load(ctx context.Context, r io.Reader) (*metainfo.MetaInfo, error) {
	data, err := ReadAll(r)
	if err != nil {
		return nil, err
	}
	return Parse(ctx, data)
}

// LargeThreshold is the size above which a .torrent counts as large for the
// parse gate. Everyday torrents (KB-scale) never wait on it.
const LargeThreshold int64 = 4 << 20

// The large-parse gate bounds the parse SPIKE (a document is held ~3x while
// it is decoded): at most maxLargeParses run at once, at most maxLargeWaiters
// more wait, each for at most largeWait — past either bound the caller gets
// ErrBusy (503) instead of queueing. It is not a bound on memory a torrent
// keeps once added (anacrolix piece state lives until the torrent is dropped).
const (
	maxLargeParses  = 2
	maxLargeWaiters = 8
)

var (
	largeParses  = make(chan struct{}, maxLargeParses)
	largeWaiters = make(chan struct{}, maxLargeParses+maxLargeWaiters)
	largeWait    = 15 * time.Second
)

// ErrBusy reports that the large-parse gate was full.
var ErrBusy = errors.New("server busy with other large .torrent files; try again")

// AcquireLarge takes a slot of the large-parse gate when size is above
// LargeThreshold. It waits at most largeWait (or until ctx ends) and refuses
// at once when too many callers already wait (ErrBusy either way). The
// returned release is always safe to call (a no-op for small documents).
func AcquireLarge(ctx context.Context, size int64) (release func(), err error) {
	if size <= LargeThreshold {
		return func() {}, nil
	}
	select {
	case largeWaiters <- struct{}{}:
	default:
		return nil, ErrBusy
	}
	timer := time.NewTimer(largeWait)
	defer timer.Stop()
	select {
	case largeParses <- struct{}{}:
		return func() {
			<-largeParses
			<-largeWaiters
		}, nil
	case <-ctx.Done():
	case <-timer.C:
	}
	<-largeWaiters
	return nil, ErrBusy
}

// Parse decodes a .torrent document already read within MaxBytes, holding a
// large-parse slot while it does when the document is large.
func Parse(ctx context.Context, data []byte) (*metainfo.MetaInfo, error) {
	if int64(len(data)) > MaxBytes {
		return nil, ErrTooLarge
	}
	release, err := AcquireLarge(ctx, int64(len(data)))
	if err != nil {
		return nil, err
	}
	defer release()
	return metainfo.Load(bytes.NewReader(data))
}
