package downloads

import (
	"errors"

	"github.com/lgldsilva/jackui/internal/streamer"
)

// errEncryptedStorageMissing fails a download whose destination is encrypted
// but for which the resolver returned no at-rest storage.
var errEncryptedStorageMissing = errors.New("encrypted destination has no at-rest storage")

// SetEncryptionResolver installs the encrypted-destination resolver. It is set
// once at boot, before Start, and nil is a valid "everything plaintext" value.
func (w *Worker) SetEncryptionResolver(r EncryptionResolver) {
	w.mu.Lock()
	w.encrypt = r
	w.mu.Unlock()
}

// encryptedStorage returns the storage override for a destination, if the
// resolver reports one. A resolver error fails the download instead of silently
// writing plaintext into an encrypted mount.
func (w *Worker) encryptedStorage(base string) (*streamer.EncryptedDownloadStorage, error) {
	w.mu.Lock()
	r := w.encrypt
	w.mu.Unlock()
	if r == nil {
		return nil, nil
	}
	return r.EncryptedStorage(base)
}
