package main

import (
	"errors"

	"github.com/lgldsilva/jackui/internal/atrestfs"
	"github.com/lgldsilva/jackui/internal/local"
)

var _ local.IdentityCrypto = (*browserCrypto)(nil)

// Identity returns the stable identity of an encrypted item (directory marker
// id or container file id) and of its ancestors, for share decisions.
func (c *browserCrypto) Identity(abs string) (local.ItemIdentity, error) {
	mountName, _, rel, err := c.mountForPath(abs)
	if err != nil {
		return local.ItemIdentity{}, err
	}
	ns, _, _, err := c.resolver.NamespaceFor(mountName)
	if err != nil {
		return local.ItemIdentity{}, err
	}
	id, err := ns.Identity(rel)
	if errors.Is(err, atrestfs.ErrNoIdentity) {
		return local.ItemIdentity{}, local.ErrNoIdentity
	}
	if err != nil {
		return local.ItemIdentity{}, err
	}
	return local.ItemIdentity{IsDir: id.IsDir, ID: id.ID, Ancestors: id.Ancestors}, nil
}
