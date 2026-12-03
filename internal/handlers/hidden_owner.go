package handlers

import (
	"context"
	"log"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// ownerUsername resolves a hidden entry's owner for UserSubpath scoping.
// ok=false means the lookup FAILED (as opposed to "auth disabled", where an
// empty username is the correct, unscoped answer).
func (uc userCache) ownerUsername(ctx context.Context, store *auth.Store, userID int) (string, bool) {
	if s, ok := uc[userID]; ok {
		return s, true
	}
	if store == nil {
		return "", true
	}
	u, err := store.GetUserByID(ctx, userID)
	if err != nil {
		log.Printf("hidden curtain: owner lookup for user %d failed (failing closed): %v", userID, err)
		return "", false
	}
	uc[userID] = u.Username
	return u.Username, true
}

// hiddenPrefixFor turns one hidden (mount, path) into an absolute prefix. When
// the owner is unknown on a UserSubpath mount, "<mount>/<path>" would point at
// the wrong directory and let the real one leak, so the whole mount root is
// hidden for this request instead.
func hiddenPrefixFor(b *local.Browser, hp streamer.HiddenLocalPathOwned, username string, ownerKnown bool) (string, error) {
	if !ownerKnown && b.IsUserSubpath(hp.Mount) {
		return b.JoinPathFor(hp.Mount, "", "")
	}
	// Lexical join, not ResolvePathFor: a resolve error (dead FUSE mount,
	// dangling symlink) must not drop the prefix and open the curtain.
	return b.JoinPathFor(hp.Mount, hp.Path, username)
}
