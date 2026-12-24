package transcode

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	keyframeIndexMax  = 32 << 20 // largest index (or moov) worth reading
	keyframeHeadBytes = 64 << 10
	keyframesMax      = 50_000 // an episode has hundreds
	keyframeCacheMax  = 128
)

var (
	errNoKeyframeIndex = errors.New("no usable keyframe index")
	errIndexBusy       = errors.New("too many keyframe index reads in progress")
	keyframeWait       = 10 * time.Second
)

// readKeyframes returns the presentation time of every indexed video keyframe,
// in seconds on the container's own clock, reading only the index.
func readKeyframes(r io.ReaderAt, size int64) ([]float64, error) {
	head, err := readRange(r, 0, min(size, keyframeHeadBytes), size)
	if err != nil {
		return nil, err
	}
	switch {
	case bytes.HasPrefix(head, []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return mkvKeyframes(r, size, head)
	case len(head) >= 8 && string(head[4:8]) == "ftyp":
		return mp4Keyframes(r, size)
	}
	return nil, errNoKeyframeIndex
}

func readRange(r io.ReaderAt, off, n, size int64) ([]byte, error) {
	if off < 0 || n <= 0 || n > keyframeIndexMax || off > size-n {
		return nil, errNoKeyframeIndex
	}
	b := make([]byte, n)
	if got, err := r.ReadAt(b, off); int64(got) < n {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	return b, nil
}

// keyframeReader reads each file's index once. A read on a stuck mount cannot be
// cancelled: the caller gives up, the read finishes on its own descriptor and
// leaves the result for the next playback.
type keyframeReader struct {
	flight singleflight.Group
	slots  chan struct{}
	cache  boundedCache[[]float64]
}

func newKeyframeReader() *keyframeReader {
	return &keyframeReader{slots: make(chan struct{}, 4), cache: newBoundedCache[[]float64](keyframeCacheMax)}
}

func (k *keyframeReader) times(ctx context.Context, src *LongCopySource) ([]float64, error) {
	if v, ok := k.cache.get(src.contentKey()); ok {
		return v, nil
	}
	ctx, cancel := context.WithTimeout(ctx, keyframeWait)
	defer cancel()
	ch := k.flight.DoChan(src.contentKey(), func() (any, error) { return k.read(src) })
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.([]float64), nil
	}
}

func (k *keyframeReader) read(src *LongCopySource) ([]float64, error) {
	select {
	case k.slots <- struct{}{}:
		defer func() { <-k.slots }()
	default:
		return nil, errIndexBusy
	}
	open := src.open
	if open == nil {
		open = openIndexFile
	}
	f, err := open(src.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	times, err := readKeyframes(f, src.Size)
	if errors.Is(err, errNoKeyframeIndex) {
		times, err = nil, nil // a fact about the file: no need to look again
	}
	if err == nil {
		k.cache.put(src.contentKey(), times)
	}
	return times, err
}

type indexFile interface {
	io.ReaderAt
	io.Closer
}

func openIndexFile(path string) (indexFile, error) {
	return os.Open(path) // #nosec G304 -- path already resolved inside a configured mount
}
