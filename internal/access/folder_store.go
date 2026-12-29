package access

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"syscall"

	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/local"
)

func resourceHash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// ruleKey is the key folder rules of a mount are stored under. Rules are
// written on the primary, so an edge serving the same mount uses its key.
func (s *Service) ruleKey(mount string) (string, error) {
	if s.MountKey != nil {
		key, ok := s.MountKey(mount)
		if !ok || key == "" {
			return "", ErrUnavailable
		}
		return key, nil
	}
	return MountFingerprint(s.Browser, mount)
}

// MountFingerprint identifies the filesystem behind a mount.
func MountFingerprint(browser *local.Browser, mount string) (string, error) {
	if browser == nil {
		return "", ErrUnavailable
	}
	root, err := browser.JoinPathFor(mount, "", "")
	if err != nil {
		return "", err
	}
	info, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	return MountFingerprintOf(root, browser.IsUserSubpath(mount), info)
}

// MountFingerprintOf reuses a bounded stat on a potentially remote mount.
func MountFingerprintOf(root string, userSubpath bool, info os.FileInfo) (string, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() {
		return "", ErrUnavailable
	}
	// A replacement filesystem may appear at the very same configured path.
	return resourceHash(fmt.Sprintf("%s\x00%t\x00%d:%d", root, userSubpath, st.Dev, st.Ino)), nil
}

const accountRulesQuery = `SELECT id,owner_id,user_id,mount,path,array_to_json(actions),deny,mount_key
FROM resource_permissions WHERE user_id=$1 AND owner_id=$2 AND mount=$3 AND (mount_key=$4 OR deny)`

func readRule(row interface{ Scan(...any) error }) (folderRule, error) {
	var r folderRule
	var actions []byte
	if err := row.Scan(&r.ID, &r.OwnerID, &r.UserID, &r.Mount, &r.Path, &actions, &r.Deny, &r.Key); err != nil {
		return r, err
	}
	return r, json.Unmarshal(actions, &r.Actions)
}

func scanRules(rows *sql.Rows) (folderRules, error) {
	defer rows.Close()
	rules := folderRules{}
	for rows.Next() {
		r, err := readRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	return rules, rows.Err()
}

func (s *Service) rulesFor(ctx context.Context, uid, owner int, mount string) (folderRules, error) {
	key, err := s.ruleKey(mount)
	if err != nil {
		return nil, err
	}
	rows, err := dbutil.ReaderFrom(ctx, s.DB).QueryContext(ctx, accountRulesQuery, uid, owner, mount, key)
	if err != nil {
		return nil, err
	}
	return scanRules(rows)
}

// Allowed applies resource exceptions inside the caller's mount and profile ceilings.
func (s *Service) Allowed(ctx context.Context, userID, ownerID int, mount, relativePath, action string, fallback bool) (bool, error) {
	rules, err := s.rulesFor(ctx, userID, ownerID, mount)
	if err != nil {
		return false, err
	}
	return rules.allowed(relativePath, action, fallback), nil
}

// FilterLocal uses one query per directory, and never edits Browser's cached entries.
func (s *Service) FilterLocal(ctx context.Context, userID, ownerID int, mount, relativePath string, entries []local.Entry) ([]local.Entry, error) {
	rules, err := s.rulesFor(ctx, userID, ownerID, mount)
	if err != nil {
		return nil, err
	}
	return rules.visible(relativePath, entries), nil
}

// Restricted reports whether folder rules limit what the account itself may
// reach. Sharing a folder limits nobody: see HasRules.
func (s *Service) Restricted(ctx context.Context, userID int) (bool, error) {
	var found bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM resource_permissions WHERE user_id=$1)`, userID).Scan(&found)
	return found, err
}

// HasRules covers every mount: it is Restricted, or sharing folders out, since
// moving files around can then change what the recipients see.
func (s *Service) HasRules(ctx context.Context, userID int) (bool, error) {
	var found bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM resource_permissions WHERE user_id=$1) OR EXISTS(SELECT 1 FROM shares WHERE owner_id=$1)`, userID).Scan(&found)
	return found, err
}

// AllowedTree guards recursive mutations. Renaming an ancestor can bypass a
// child rule or move unrelated content under a live sharing grant.
func (s *Service) AllowedTree(ctx context.Context, userID, ownerID int, mount, relativePath, action string, fallback bool) (bool, error) {
	rules, err := s.rulesFor(ctx, userID, ownerID, mount)
	if err != nil || !rules.allowed(relativePath, action, fallback) {
		return false, err
	}
	for _, r := range rules {
		if r.Deny && (action == "move" || action == "rename") && within(r.Path, relativePath) {
			return false, nil
		}
		if r.Path != relativePath && within(relativePath, r.Path) {
			return false, nil
		}
	}
	return s.clearOfShares(ctx, userID, mount, relativePath)
}

func (s *Service) clearOfShares(ctx context.Context, userID int, mount, relativePath string) (bool, error) {
	rows, err := dbutil.ReaderFrom(ctx, s.DB).QueryContext(ctx, `SELECT path FROM shares WHERE owner_id=$1 AND mount=$2`, userID, mount)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var granted string
		if err := rows.Scan(&granted); err != nil {
			return false, err
		}
		if within(relativePath, granted) {
			return false, nil
		}
	}
	return rows.Err() == nil, rows.Err()
}

// FilterTree evaluates a batch without a query per entry. Paths are relative
// to the caller's mount root, with the private username prefix already removed.
func (s *Service) FilterTree(ctx context.Context, userID, ownerID int, mount string, entries []local.Entry) ([]local.Entry, error) {
	rules, err := s.rulesFor(ctx, userID, ownerID, mount)
	if err != nil {
		return nil, err
	}
	return rules.visibleTree(entries), nil
}
