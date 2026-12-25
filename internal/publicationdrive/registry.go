package publicationdrive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrRegistryInvalid  = errors.New("publicationdrive: invalid destination or grant")
	ErrRegistryExists   = errors.New("publicationdrive: already exists")
	ErrRegistryNotFound = errors.New("publicationdrive: not found")
	// ErrRegistryInUse: an encrypted destination must start fresh, but
	// uploads journaled under that account and logical id survive (an
	// earlier destination with the same key): a pending session would
	// resume and mix plain and encrypted bytes in one file.
	ErrRegistryInUse = errors.New("publicationdrive: destination key has earlier uploads")
)

// maxIDLen bounds every identifier the registry stores.
const maxIDLen = 256

// Destination is one row of publication_drive_destinations.
type Destination struct {
	AccountID string    `json:"accountId"`
	LogicalID string    `json:"logicalId"`
	FolderID  string    `json:"folderId"`
	DriveID   string    `json:"driveId"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"createdAt"`
	// SeedPath is where the folder is mounted on the PRIMARY ("" = cannot be
	// seeded from; see SetDestinationSeedPath).
	SeedPath string `json:"seedPath"`
	// Encrypted destinations hold rclone crypt objects (see CryptProvider);
	// fixed at creation.
	Encrypted bool `json:"encrypted"`
	// PerUser destinations keep each user's files in a folder named after
	// them, private to that user (migration 0045). Needs a SeedPath.
	PerUser bool `json:"perUser"`
}

// Grant is one row of publication_drive_grants, with the user's name.
type Grant struct {
	UserID    int64     `json:"userId"`
	Username  string    `json:"username"`
	AccountID string    `json:"accountId"`
	LogicalID string    `json:"logicalId"`
	CreatedAt time.Time `json:"createdAt"`
}

// Registry manages the publication destinations (migration 0024) and the
// grants of who may publish to them (0025) for an administrator. It only
// writes rows: SQLDestinationGuard checks the folder on Drive at use time and
// SQLAuthorizer decides each publication.
//
// A destination's folder is fixed once created: objects already published
// there are read back through it, so moving it would make them unreadable
// (fail closed) rather than move them. Delete and re-create to repoint.
// Disabling or deleting a destination stops every publication AND readback
// there; deleting it also removes its grants. Safe for concurrent use.
type Registry struct{ db *sql.DB }

func NewRegistry(db *sql.DB) (*Registry, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: no database", ErrRegistryInvalid)
	}
	return &Registry{db: db}, nil
}

// validID: non-empty, trimmed, bounded, printable, and free of the
// characters that would change a Drive API path or query.
func validID(s string, required bool) bool {
	if s == "" {
		return !required
	}
	if len(s) > maxIDLen || !utf8.ValidString(s) || strings.TrimSpace(s) != s || strings.ContainsAny(s, "/?#%\\") {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validKey(account, logical string) bool {
	return validID(account, true) && validID(logical, true)
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

const (
	pgUnique     = "23505"
	pgForeignKey = "23503"
	pgCheck      = "23514"
)

func (r *Registry) CreateDestination(ctx context.Context, d Destination) error {
	seedPath, seedOK := cleanSeedPath(d.SeedPath)
	if !validKey(d.AccountID, d.LogicalID) || !validID(d.FolderID, true) || d.FolderID == "root" || !validID(d.DriveID, false) || !seedOK || (d.PerUser && seedPath == "") {
		return ErrRegistryInvalid
	}
	if d.Encrypted {
		if err := r.refuseEarlierUploads(ctx, d.AccountID, d.LogicalID); err != nil {
			return err
		}
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, drive_id, enabled, seed_path, encrypted, per_user)
	 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, d.AccountID, d.LogicalID, d.FolderID, d.DriveID, d.Enabled, seedPath, d.Encrypted, d.PerUser)
	return r.privacyChanged(ctx, destinationRefused(err))
}

func (r *Registry) refuseEarlierUploads(ctx context.Context, account, logical string) error {
	var earlier bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM publication_drive_uploads
	 WHERE account_id = $1 AND destination_id = $2)`, account, logical).Scan(&earlier)
	if err == nil && earlier {
		err = ErrRegistryInUse
	}
	return err
}

func (r *Registry) Destinations(ctx context.Context) ([]Destination, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT account_id, logical_id, folder_id, drive_id, enabled, created_at, seed_path, encrypted, per_user
	 FROM publication_drive_destinations ORDER BY account_id, logical_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Destination{}
	for rows.Next() {
		var d Destination
		if err := rows.Scan(&d.AccountID, &d.LogicalID, &d.FolderID, &d.DriveID, &d.Enabled, &d.CreatedAt, &d.SeedPath, &d.Encrypted, &d.PerUser); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrRegistryNotFound
	}
	return nil
}

func (r *Registry) SetDestinationEnabled(ctx context.Context, account, logical string, enabled bool) error {
	if !validKey(account, logical) {
		return ErrRegistryInvalid
	}
	return affected(r.db.ExecContext(ctx, `UPDATE publication_drive_destinations SET enabled = $3
	 WHERE account_id = $1 AND logical_id = $2`, account, logical, enabled))
}

func (r *Registry) DeleteDestination(ctx context.Context, account, logical string) error {
	if !validKey(account, logical) {
		return ErrRegistryInvalid
	}
	return affected(r.db.ExecContext(ctx, `DELETE FROM publication_drive_destinations
	 WHERE account_id = $1 AND logical_id = $2`, account, logical))
}

// Grant lets userID publish to the destination. The anonymous user 0 is
// refused here; SQLAuthorizer additionally requires the user to be an
// active user or admin when it is used.
func (r *Registry) Grant(ctx context.Context, userID int64, account, logical string) error {
	if userID <= 0 || !validKey(account, logical) {
		return ErrRegistryInvalid
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1, $2, $3)`,
		userID, account, logical)
	switch pgCode(err) {
	case pgUnique:
		return ErrRegistryExists
	case pgForeignKey:
		return ErrRegistryNotFound
	}
	return err
}

func (r *Registry) Grants(ctx context.Context) ([]Grant, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT g.user_id, u.username, g.account_id, g.logical_id, g.created_at
	 FROM publication_drive_grants g JOIN users u ON u.id = g.user_id
	 ORDER BY g.account_id, g.logical_id, u.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Grant{}
	for rows.Next() {
		var g Grant
		if err := rows.Scan(&g.UserID, &g.Username, &g.AccountID, &g.LogicalID, &g.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (r *Registry) Revoke(ctx context.Context, userID int64, account, logical string) error {
	if userID <= 0 || !validKey(account, logical) {
		return ErrRegistryInvalid
	}
	return affected(r.db.ExecContext(ctx, `DELETE FROM publication_drive_grants
	 WHERE user_id = $1 AND account_id = $2 AND logical_id = $3`, userID, account, logical))
}

// UserDestination is what a user may publish to: no Drive folder, and of
// the seed path only whether one is set.
type UserDestination struct {
	SeedNode  string `json:"seedNode,omitempty"`
	AccountID string `json:"accountId"`
	LogicalID string `json:"logicalId"`
	// Seedable: a direct publication there can be kept seeding from Drive.
	Seedable bool `json:"seedable"`
	// Encrypted: files there are readable only through JackUI (or rclone with
	// the password), not in Google Drive.
	Encrypted bool `json:"encrypted"`
}

// GrantedTo lists the enabled destinations userID holds a grant for. It
// does not check the user's role or status: SQLAuthorizer does, on every
// publication.
func (r *Registry) GrantedTo(ctx context.Context, userID int64) ([]UserDestination, error) {
	out := []UserDestination{}
	if userID <= 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT g.account_id, g.logical_id, d.encrypted, d.seed_path <> '',
 CASE WHEN d.seed_path <> '' THEN COALESCE((SELECT node_id FROM publication_seed_worker
 WHERE seen_at > clock_timestamp() - interval '3 minutes'),'') ELSE '' END FROM publication_drive_grants g
	 JOIN publication_drive_destinations d ON d.account_id = g.account_id AND d.logical_id = g.logical_id
	 WHERE g.user_id = $1 AND d.enabled ORDER BY g.account_id, g.logical_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var d UserDestination
		if err := rows.Scan(&d.AccountID, &d.LogicalID, &d.Encrypted, &d.Seedable, &d.SeedNode); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
