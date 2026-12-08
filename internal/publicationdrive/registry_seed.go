package publicationdrive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// maxSeedPathLen bounds a destination's seed_path (0027's CHECK allows 4096).
const maxSeedPathLen = 4096

// cleanSeedPath validates a destination's seed_path: "" (not seedable) or an
// absolute, traversal-free, EXISTING directory other than "/", returned
// cleaned. The directory is checked on the node serving the admin request:
// set it from the primary, where the Drive folder is mounted.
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
	if st, err := os.Stat(clean); err != nil || !st.IsDir() {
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
	return affected(r.db.ExecContext(ctx, `UPDATE publication_drive_destinations SET seed_path = $3
	 WHERE account_id = $1 AND logical_id = $2`, account, logical, clean))
}
