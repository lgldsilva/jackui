package atreststorage

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/lgldsilva/jackui/internal/atrest"
)

// replacePolicy returns the stale-container policy for a download client.
// Relocated seeding only ever reads completed containers, so it never gets one.
func (c *Client) replacePolicy() func(infoHash, plainAbs string) bool {
	if len(c.spec.SeedPaths) > 0 {
		return nil
	}
	return c.spec.Replaceable
}

// startWriter resumes the container already in f, or creates a new one. An
// existing container this download cannot resume is replaced in place only
// when it is provably an abandoned partial (containerVerdict) AND the owner
// allows it; otherwise the verdict fails the write closed.
func (h *fileHandle) startWriter(f *os.File, existing int64) (*atrest.Writer, error) {
	if existing > 0 {
		abandoned, verdict := containerVerdict(f, h.path, h.size, h.key)
		if verdict == nil {
			return atrest.OpenWriter(f, h.key)
		}
		if !abandoned || h.mayReplace == nil || !h.mayReplace() {
			return nil, verdict
		}
		// Truncating the descriptor opened with O_NOFOLLOW (and same-file
		// checked) replaces exactly this container, never a swapped link.
		if err := f.Truncate(0); err != nil {
			return nil, fmt.Errorf("atreststorage: replace %s: %w", h.path, err)
		}
		log.Printf("atreststorage: replaced an abandoned container at %s (%v)", h.path, verdict)
	}
	return atrest.Create(f, h.size, h.key, nil)
}

// containerVerdict checks the container in f. verdict is nil when this
// download can resume it; otherwise it is the reason, and abandoned says
// whether the container is provably an abandoned partial that may go:
//
//   - a header that does not parse or open under this scope is unreadable to
//     JackUI anyway (a header cut short by a crash inside Create included);
//   - a header of another plaintext size counts only while some unit was never
//     sealed: a FULLY sealed container is a finished file (an upload, a
//     migrated or promoted file, a completed download whose row is gone) and
//     is never truncated;
//   - an I/O failure, on the header or on the sealed-ness probe, proves
//     nothing and keeps the container.
func containerVerdict(f io.ReaderAt, path string, size int64, scopeKey []byte) (abandoned bool, verdict error) {
	raw := make([]byte, atrest.HeaderSize)
	n, err := f.ReadAt(raw, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("atreststorage: header %s: %w", path, err)
	}
	if n < atrest.HeaderSize {
		// Cut short before the header was even complete: never a finished file.
		return true, fmt.Errorf("%w: short header in %s", atrest.ErrFormat, path)
	}
	hdr, err := atrest.ParseHeader(raw)
	if err == nil {
		_, err = atrest.UnwrapFileKey(raw, scopeKey)
	}
	if err != nil {
		return isUnreadableHeader(err), err
	}
	if hdr.PlaintextSize == size {
		return false, nil
	}
	sealed, serr := atrest.UnitsWritten(f, hdr)
	return serr == nil && !sealed, fmt.Errorf("%w: %s", ErrSizeMismatch, path)
}

// isUnreadableHeader reports a header that is not a container at all (cut
// short or garbage), as opposed to a read failure. A well-formed header under
// another key (ErrKey) or a newer format (ErrVersion, e.g. after a binary
// rollback) may be a finished file: it is kept, never truncated.
func isUnreadableHeader(err error) bool {
	for _, bad := range []error{atrest.ErrFormat, atrest.ErrNotEncrypted} {
		if errors.Is(err, bad) {
			return true
		}
	}
	return false
}
