package local

import (
	"errors"
	"io/fs"
	"log"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
)

// msgEncryptionUnavailable is the 503 body when a node has no key store.
const msgEncryptionUnavailable = "encrypted mounts are not available on this node"

// msgMountRekeying is the public answer while a mount's scope key rotates.
const msgMountRekeying = "this encrypted mount is being re-keyed; try again when the rotation completes"

// PublicFSError is what a client sees for a filesystem error on paths. On a
// plaintext mount it is err itself (unchanged behaviour); when any path is
// inside an encrypted mount the error may carry key-store detail or protected
// on-disk names, so it is logged and replaced by a generic one.
func PublicFSError(b *lb.Browser, err error, paths ...string) error {
	if err == nil || b == nil {
		return err
	}
	encrypted := false
	for _, p := range paths {
		if _, ok := b.EncryptedMountOf(p); ok {
			encrypted = true
			break
		}
	}
	if !encrypted {
		return err
	}
	log.Printf("local: encrypted mount operation failed: %s", httpshared.SanitizeForLog(err.Error()))
	switch {
	case errors.Is(err, lb.ErrEncryptionUnavailable):
		return errors.New(msgEncryptionUnavailable)
	case errors.Is(err, lb.ErrMountRekeying), errors.Is(err, atrestfs.ErrRetired):
		return errors.New(msgMountRekeying)
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("not found")
	case errors.Is(err, fs.ErrExist):
		return errors.New("an item with this name already exists at the destination")
	case errors.Is(err, errTransferMismatch):
		return errTransferMismatch
	case errors.Is(err, errSymlinkSource):
		return errSymlinkSource
	default:
		return errors.New("operation failed")
	}
}
