package publicationdrive

import (
	"context"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxSeedPathLen bounds a destination's seed_path (0027's CHECK allows 4096).
const maxSeedPathLen = 4096

// cleanSeedPath validates a destination's seed_path: "" (not seedable) or an
// absolute, traversal-free path other than "/", returned cleaned. Syntax
// only: the Drive folder is mounted on the primary while any node may serve
// the admin request, so existence is not checked here; the seed reconciler
// reports a missing mount on each request.
func cleanSeedPath(p string) (string, bool) {
	if p == "" {
		return "", true
	}
	if len(p) > maxSeedPathLen || !utf8.ValidString(p) || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return "", false
		}
	}
	clean := filepath.Clean(p)
	if clean == "/" {
		return "", false
	}
	return clean, true
}

// SetDestinationSeedPath sets (or clears, with "") the directory where the
// destination's Drive folder is mounted on the PRIMARY, from which the
// primary may keep seeding direct publications (publicationseed).
func (r *Registry) SetDestinationSeedPath(ctx context.Context, account, logical, seedPath string) error {
	clean, ok := cleanSeedPath(seedPath)
	if !validKey(account, logical) || !ok {
		return ErrRegistryInvalid
	}
	return r.privacyChanged(ctx, destinationRefused(affected(r.db.ExecContext(ctx, `UPDATE publication_drive_destinations SET seed_path = $3
	 WHERE account_id = $1 AND logical_id = $2`, account, logical, clean))))
}
