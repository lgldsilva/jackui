package vault

import "strings"

// Rights is the effective permission on one item for one user.
type Rights uint8

const (
	// Deny means the request must be refused.
	Deny Rights = iota
	// Read allows browsing, playback and subtitle extraction.
	Read
	// Write allows everything Read does plus rename, move and edit inside the
	// granted scope. Deletion and re-sharing stay owner-only and are enforced
	// by the handler, not by Rights.
	Write
)

// String is for logs (never for policy decisions).
func (r Rights) String() string {
	switch r {
	case Read:
		return "read"
	case Write:
		return "write"
	default:
		return "deny"
	}
}

// AllowsRead reports whether r permits reading.
func (r Rights) AllowsRead() bool { return r >= Read }

// AllowsWrite reports whether r permits editing.
func (r Rights) AllowsWrite() bool { return r >= Write }

// Mount is the part of an ExternalMount that access depends on.
type Mount struct {
	Name         string
	AllowedUsers []string // empty = every authenticated user
	UserSubpath  bool
}

// Target identifies the item being requested. ItemID is the container file
// identity or the directory identity; Ancestors carries the identities of the
// enclosing directories (nearest first or any order), so a share on a folder
// covers everything inside it. OwnerUser is the subpath owner on UserSubpath
// mounts and empty otherwise.
type Target struct {
	OwnerUser   string
	ItemID      [16]byte
	AncestorIDs [][16]byte
}

// Share is one active grant. Revoked shares must be filtered by the caller, but
// Revoked is checked here as defence in depth: a stale row must never grant.
type Share struct {
	RecipientUser string
	ItemID        [16]byte
	CanWrite      bool
	Revoked       bool
}

// Decide returns the effective rights of user on a target. Rules, in order:
//
//  1. an admin keeps management powers (write);
//  2. the mount's allow-list must include the user (empty = all);
//  3. a mount without per-user subdirectories is open to every allowed user;
//  4. with per-user subdirectories, the owner of the subtree keeps write;
//  5. otherwise an explicit share on the item or one of its ancestors grants
//     read (or write when the share allows writing);
//  6. everything else is Deny.
//
// The function is pure: no I/O, no clocks, no globals.
func Decide(m Mount, user string, admin bool, t Target, shares []Share) Rights {
	if user == "" {
		return Deny
	}
	if admin {
		return Write
	}
	if !allowedOnMount(m, user) {
		return Deny
	}
	if !m.UserSubpath {
		return Write
	}
	if t.OwnerUser != "" && strings.EqualFold(t.OwnerUser, user) {
		return Write
	}
	if best := sharedRights(user, t, shares); best != Deny {
		return best
	}
	return Deny
}

// allowedOnMount checks the mount's allow-list. User matching is
// case-insensitive, mirroring the login layer's usernames.
func allowedOnMount(m Mount, user string) bool {
	if len(m.AllowedUsers) == 0 {
		return true
	}
	for _, u := range m.AllowedUsers {
		if strings.EqualFold(strings.TrimSpace(u), user) {
			return true
		}
	}
	return false
}

// sharedRights finds the strongest active share covering the target (the item
// itself or an ancestor). Write wins over read; a revoked share is skipped.
func sharedRights(user string, t Target, shares []Share) Rights {
	best := Deny
	for _, s := range shares {
		if s.Revoked || !strings.EqualFold(s.RecipientUser, user) {
			continue
		}
		if !covers(s.ItemID, t) {
			continue
		}
		if s.CanWrite {
			return Write
		}
		best = Read
	}
	return best
}

// covers reports whether item is the target or one of its ancestors.
func covers(item [16]byte, t Target) bool {
	if item == t.ItemID {
		return true
	}
	for _, a := range t.AncestorIDs {
		if item == a {
			return true
		}
	}
	return false
}
