package local

import (
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/config"
)

// ErrNoIdentity reports an item on an encrypted mount that has no sealed
// identity yet (a legacy plaintext entry the migration has not converted).
// Shares bind to identities, so such an item can be neither shared nor
// reached through a share.
var ErrNoIdentity = errors.New("local: item has no encrypted identity")

// ErrMountRekeying reports an encrypted mount whose scope key is being
// rotated: every at-rest access is refused until the rotation completes.
var ErrMountRekeying = errors.New("local: encrypted mount is being re-keyed")

// ErrNotEncryptedMount reports an identity lookup on a plaintext mount.
var ErrNotEncryptedMount = errors.New("local: mount is not encrypted")

// ItemIdentity is the stable identity of an item on an encrypted mount and of
// the directories above it (nearest first, mount root last). It survives
// renames and moves inside the mount.
type ItemIdentity struct {
	IsDir     bool
	ID        [16]byte
	Ancestors [][16]byte
}

// IdentityCrypto is implemented by MountCrypto implementations that can
// resolve identities (the production at-rest layer does).
type IdentityCrypto interface {
	Identity(abs string) (ItemIdentity, error)
}

// IdentityFor resolves rel (already scoped to the subtree owner on per-user
// mounts) on an encrypted mount and returns its identity. Path safety is the
// same as every other resolve: traversal and symlink escapes are refused first.
func (b *Browser) IdentityFor(mount, rel string) (ItemIdentity, error) {
	if !b.MountEncrypted(mount) {
		return ItemIdentity{}, fmt.Errorf("%w: %q", ErrNotEncryptedMount, mount)
	}
	abs, err := b.ResolvePath(mount, rel)
	if err != nil {
		return ItemIdentity{}, err
	}
	ic, ok := b.cryptoImpl().(IdentityCrypto)
	if !ok {
		return ItemIdentity{}, ErrEncryptionUnavailable
	}
	return ic.Identity(abs)
}

// MountConfig returns the effective settings of a mount by name (the
// restricted twin when names collide, same view as UserCanAccess).
func (b *Browser) MountConfig(name string) (config.ExternalMount, bool) {
	return b.findMount(name)
}
