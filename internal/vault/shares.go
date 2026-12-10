package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Share item kinds, as stored in atrest_shares.item_kind.
const (
	ItemFile = "file"
	ItemDir  = "dir"
)

var (
	// ErrShareNotFound reports an unknown share id.
	ErrShareNotFound = errors.New("vault: share not found")
	// ErrShareInvalid reports a share request that can never be stored (bad
	// kind, empty identity, sharing with oneself).
	ErrShareInvalid = errors.New("vault: invalid share")
)

// ShareRecord is one stored share, with the scope's mount and both users'
// names resolved for the API.
type ShareRecord struct {
	ID                string
	ScopeID           string
	MountName         string
	OwnerUserID       int64
	OwnerUsername     string
	ItemKind          string
	ItemID            [16]byte
	MountPath         string
	RecipientUserID   int64
	RecipientUsername string
	CanWrite          bool
	CreatedAt         time.Time
	Revoked           bool
}

// Access converts the record to the pure decision input of Decide.
func (r ShareRecord) Access() Share {
	return Share{
		OwnerUser:     r.OwnerUsername,
		RecipientUser: r.RecipientUsername,
		ItemID:        r.ItemID,
		CanWrite:      r.CanWrite,
		Revoked:       r.Revoked,
	}
}

// NewShare is a grant request. MountPath is the owner-relative plaintext path
// at grant time: it is only a display hint (the grant follows ItemID).
type NewShare struct {
	Scope           Scope
	OwnerUserID     int64
	ItemKind        string
	ItemID          [16]byte
	MountPath       string
	RecipientUserID int64
	CanWrite        bool
}

// validate refuses requests that can never be stored.
func (n NewShare) validate() error {
	switch {
	case n.ItemKind != ItemFile && n.ItemKind != ItemDir:
		return fmt.Errorf("%w: item kind %q", ErrShareInvalid, n.ItemKind)
	case n.ItemID == [16]byte{}:
		return fmt.Errorf("%w: empty item identity", ErrShareInvalid)
	case n.Scope.ID == "":
		return fmt.Errorf("%w: empty scope", ErrShareInvalid)
	case n.OwnerUserID <= 0 || n.RecipientUserID <= 0:
		return fmt.Errorf("%w: missing user", ErrShareInvalid)
	case n.OwnerUserID == n.RecipientUserID:
		return fmt.Errorf("%w: owner and recipient are the same user", ErrShareInvalid)
	}
	return nil
}

// shareSelect reads shares with their mount and user names. Every caller adds
// its own WHERE clause.
const shareSelect = `
	SELECT s.id, s.scope_id, sc.mount_name, s.owner_user_id, ou.username,
	       s.item_kind, s.item_id, s.mount_path, s.recipient_user_id, ru.username,
	       s.can_write, s.created_at, s.revoked_at
	FROM atrest_shares s
	JOIN atrest_scopes sc ON sc.id = s.scope_id
	JOIN users ou ON ou.id = s.owner_user_id
	JOIN users ru ON ru.id = s.recipient_user_id`

// Share returns one share by id, revoked or not.
func (s *Store) Share(ctx context.Context, id string) (ShareRecord, error) {
	recs, err := s.queryShares(ctx, shareSelect+` WHERE s.id = ?`, id)
	if err != nil {
		return ShareRecord{}, err
	}
	if len(recs) == 0 {
		return ShareRecord{}, ErrShareNotFound
	}
	return recs[0], nil
}

// SharesOnItem lists the active shares granted on one item.
func (s *Store) SharesOnItem(ctx context.Context, scopeID string, item [16]byte) ([]ShareRecord, error) {
	return s.queryShares(ctx, shareSelect+`
		WHERE s.scope_id = ? AND s.item_id = ? AND s.revoked_at IS NULL
		ORDER BY ru.username`, scopeID, item[:])
}

// SharesForRecipient lists every active share granted to a user, any mount.
func (s *Store) SharesForRecipient(ctx context.Context, recipient int64) ([]ShareRecord, error) {
	return s.queryShares(ctx, shareSelect+`
		WHERE s.recipient_user_id = ? AND s.revoked_at IS NULL
		ORDER BY sc.mount_name, ou.username, s.mount_path`, recipient)
}

// ActiveShares lists a recipient's active shares inside one scope: the rows
// the access decision needs for a request on that mount.
func (s *Store) ActiveShares(ctx context.Context, scopeID string, recipient int64) ([]ShareRecord, error) {
	return s.queryShares(ctx, shareSelect+`
		WHERE s.scope_id = ? AND s.recipient_user_id = ? AND s.revoked_at IS NULL`, scopeID, recipient)
}

// queryShares runs one share query and scans every row.
func (s *Store) queryShares(ctx context.Context, query string, args ...any) ([]ShareRecord, error) {
	rows, err := s.db.QueryContext(ctx, dbutil.Rebind(query), args...)
	if err != nil {
		return nil, fmt.Errorf("vault: query shares: %w", err)
	}
	defer rows.Close()
	var out []ShareRecord
	for rows.Next() {
		rec, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// scanShare reads one row of shareSelect.
func scanShare(rows *sql.Rows) (ShareRecord, error) {
	var rec ShareRecord
	var item []byte
	var revoked sql.NullTime
	if err := rows.Scan(&rec.ID, &rec.ScopeID, &rec.MountName, &rec.OwnerUserID, &rec.OwnerUsername,
		&rec.ItemKind, &item, &rec.MountPath, &rec.RecipientUserID, &rec.RecipientUsername,
		&rec.CanWrite, &rec.CreatedAt, &revoked); err != nil {
		return ShareRecord{}, fmt.Errorf("vault: scan share: %w", err)
	}
	if len(item) != len(rec.ItemID) {
		return ShareRecord{}, fmt.Errorf("vault: share %s has a %d-byte item identity", rec.ID, len(item))
	}
	copy(rec.ItemID[:], item)
	rec.Revoked = revoked.Valid
	return rec, nil
}
