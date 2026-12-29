package handlers

import (
	"context"
	"log"
	"path/filepath"
	"strings"
	"sync"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// hiddenLocalPrefixes resolves the user's (or, for includeAll, every user's)
// hidden local (mount, path) entries to absolute on-disk path prefixes, so a
// download whose file lives under a hidden local folder can be matched by path.
// Resolution honours UserSubpath mounts by resolving under the OWNER's scope.
// Every failure fails CLOSED by widening to a mount root: over-hiding until the
// next request is preferable to leaking a hidden folder.
func hiddenLocalPrefixes(ctx context.Context, s *streamer.Streamer, b *local.Browser, authStore *auth.Store, userID int, includeAll bool) []string {
	prefixes, _ := resolveHiddenPrefixes(ctx, s, b, authStore, userID, includeAll)
	return prefixes
}

// resolveHiddenPrefixes is hiddenLocalPrefixes, telling too whether a failure
// widened them: fine for a listing, no reason to give up on a queued move.
func resolveHiddenPrefixes(ctx context.Context, s *streamer.Streamer, b *local.Browser, authStore *auth.Store, userID int, includeAll bool) (prefixes []string, widened bool) {
	if b == nil {
		return nil, false
	}
	// Detached: whether the curtain holds must not depend on the request staying
	// connected (a cancelled read used to read as "nothing hidden").
	dctx, dcancel := httpshared.DetachedCtx(ctx)
	defer dcancel()
	owned, err := collectHiddenLocalPaths(dctx, s, userID, includeAll)
	if err != nil {
		log.Printf("hidden curtain: hidden local paths query failed (failing closed: hiding every mount): %v", err)
		return allMountRoots(b), true
	}
	r := prefixResolver{ctx: dctx, b: b, store: authStore, names: map[int]string{}, failed: map[int]bool{}}
	out := make([]string, 0, len(owned))
	for _, hp := range owned {
		if abs, ok := r.prefix(hp); ok {
			out = append(out, abs)
		}
	}
	return out, r.widened
}

// collectHiddenLocalPaths fetches the hidden local paths for a single user, or
// for everyone when includeAll is set (admin view).
func collectHiddenLocalPaths(parent context.Context, s *streamer.Streamer, userID int, includeAll bool) ([]streamer.HiddenLocalPathOwned, error) {
	ctx, cancel := httpshared.DetachedCtx(parent)
	defer cancel()
	if includeAll {
		return s.Favorites().HiddenLocalPathsAll(ctx)
	}
	paths, err := s.Favorites().HiddenLocalPaths(ctx, userID)
	if err != nil {
		return nil, err
	}
	owned := make([]streamer.HiddenLocalPathOwned, 0, len(paths))
	for _, p := range paths {
		owned = append(owned, streamer.HiddenLocalPathOwned{UserID: userID, Mount: p.Mount, Path: p.Path})
	}
	return owned, nil
}

// allMountRoots is the fail-closed prefix set: every configured mount root,
// read from the raw config so restricted (AllowedUsers) mounts and duplicate
// names are covered too.
func allMountRoots(b *local.Browser) []string {
	mounts := b.Config()
	out := make([]string, 0, len(mounts))
	for _, m := range mounts {
		if m.Path == "" {
			continue
		}
		if root, err := filepath.Abs(m.Path); err == nil {
			out = append(out, root)
		}
	}
	return out
}

// unknownHiddenMounts records mounts already logged as unknown (per process).
var unknownHiddenMounts sync.Map

// prefixResolver turns hidden entries into prefixes for one request, caching
// owner lookups — failures included, so an auth outage costs one query and one
// log line per owner rather than per entry.
type prefixResolver struct {
	ctx    context.Context
	b      *local.Browser
	store  *auth.Store
	names  map[int]string
	failed map[int]bool
	// widened: some entry stands as its whole mount.
	widened bool
}

func (r *prefixResolver) prefix(hp streamer.HiddenLocalPathOwned) (string, bool) {
	root, err := r.b.MatchPathFor(hp.Mount, "", "")
	if err != nil || root == "" {
		// The mount is gone from the config: no live mount path can sit under
		// it, and its old on-disk location is unknown, so there is nothing to
		// match. Logged once per mount so a renamed mount is visible without
		// flooding the polled downloads endpoint.
		if _, seen := unknownHiddenMounts.LoadOrStore(hp.Mount, true); !seen {
			log.Printf("hidden curtain: hidden entries on unknown mount %q skipped: %v", hp.Mount, err)
		}
		return "", false
	}
	rel := normHiddenRel(hp.Path)
	if rel == "" {
		// Mirrors the local browser, which ignores root-like entries ("/", ".",
		// ".."): honouring one would hide a whole shared mount from every user.
		return "", false
	}
	username, known := r.owner(hp.UserID)
	if !known && r.b.IsUserSubpath(hp.Mount) {
		// Without the owner, "<mount>/<path>" would point at the wrong
		// directory and let the real one leak.
		r.widened = true
		return root, true
	}
	// Lexical join, not ResolvePathFor: a resolve error (dead FUSE mount,
	// dangling symlink) must not drop the prefix and open the curtain.
	abs, err := r.b.MatchPathFor(hp.Mount, rel, username)
	if err != nil || abs == "" {
		log.Printf("hidden curtain: cannot join hidden path %q on mount %q (failing closed to the mount root): %v", hp.Path, hp.Mount, err)
		r.widened = true
		return root, true
	}
	return abs, true
}

// owner resolves a hidden entry's owner for UserSubpath scoping. known=false
// means the lookup FAILED (as opposed to "auth disabled", where an empty
// username is the correct, unscoped answer).
func (r *prefixResolver) owner(userID int) (name string, known bool) {
	if name, ok := r.names[userID]; ok {
		return name, true
	}
	if r.failed[userID] {
		return "", false
	}
	if r.store == nil {
		return "", true
	}
	u, err := r.store.GetUserByID(r.ctx, userID)
	if err != nil {
		log.Printf("hidden curtain: owner lookup for user %d failed (failing closed): %v", userID, err)
		r.failed[userID] = true
		return "", false
	}
	r.names[userID] = u.Username
	return u.Username, true
}

// normHiddenRel mirrors handlers/local.normLocalRel, so a stored path hides
// here exactly what it hides in the local browser.
func normHiddenRel(p string) string {
	return strings.TrimPrefix(filepath.Clean("/"+p), "/")
}
