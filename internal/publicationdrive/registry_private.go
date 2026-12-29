package publicationdrive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"github.com/lgldsilva/jackui/internal/privateroots"
)

// ErrRegistryPrivate: 0045 refused the change. A destination becomes (or stops
// being) private only while it has no publication, and private and common
// destinations never share a folder.
var ErrRegistryPrivate = errors.New("publicationdrive: the destination cannot be private as asked")

const pgPrivate = "JKP02"

// destinationRefused names the database's refusals of a destination row.
func destinationRefused(err error) error {
	switch pgCode(err) {
	case pgUnique:
		return ErrRegistryExists
	case pgCheck:
		return ErrRegistryInvalid
	case pgPrivate:
		return fmt.Errorf("%w: %w", ErrRegistryPrivate, err)
	}
	return err
}

// DestinationPatch leaves omitted fields unchanged.
type DestinationPatch struct {
	Enabled  *bool   `json:"enabled"`
	SeedPath *string `json:"seedPath"`
	PerUser  *bool   `json:"perUser"`
}

// PatchDestination lets the privacy trigger judge the final row in one write.
func (r *Registry) PatchDestination(ctx context.Context, account, logical string, patch DestinationPatch) error {
	if !validKey(account, logical) {
		return ErrRegistryInvalid
	}
	if patch.SeedPath == nil && patch.PerUser == nil {
		if patch.Enabled == nil {
			return ErrRegistryInvalid
		}
		return r.SetDestinationEnabled(ctx, account, logical, *patch.Enabled)
	}
	if patch.SeedPath != nil {
		clean, ok := cleanSeedPath(*patch.SeedPath)
		if !ok {
			return ErrRegistryInvalid
		}
		patch.SeedPath = &clean
	}
	err := affected(r.db.ExecContext(ctx, `UPDATE publication_drive_destinations
	 SET seed_path = COALESCE($3, seed_path), per_user = COALESCE($4, per_user),
	     enabled = COALESCE($5, enabled)
	 WHERE account_id = $1 AND logical_id = $2`, account, logical, patch.SeedPath, patch.PerUser, patch.Enabled))
	return r.privacyChanged(ctx, destinationRefused(err))
}

// SetDestinationPerUser splits a destination by user, or stops doing so.
func (r *Registry) SetDestinationPerUser(ctx context.Context, account, logical string, perUser bool) error {
	if !validKey(account, logical) {
		return ErrRegistryInvalid
	}
	return r.privacyChanged(ctx, destinationRefused(affected(r.db.ExecContext(ctx, `UPDATE publication_drive_destinations SET per_user = $3
	 WHERE account_id = $1 AND logical_id = $2`, account, logical, perUser))))
}

// privacyChanged closes a folder that just became private on this node at once
// instead of at its next refresh. The change itself is already done.
func (r *Registry) privacyChanged(ctx context.Context, err error) error {
	if err == nil {
		if lerr := privateroots.Default.Load(ctx, r.db); lerr != nil {
			slog.WarnContext(ctx, "private Drive folders: refresh failed", "err", lerr)
		}
	}
	return err
}

// UserFolder is the folder userID publishes into at the destination: their
// username when it is split by user, "" otherwise. An unknown user or
// destination is an error, never "".
func (r *Registry) UserFolder(ctx context.Context, userID int64, account, logical string) (string, error) {
	var perUser bool
	var name string
	err := r.db.QueryRowContext(ctx, `SELECT d.per_user, u.username FROM publication_drive_destinations d
	 JOIN users u ON u.id = $1 WHERE d.account_id = $2 AND d.logical_id = $3`, userID, account, logical).Scan(&perUser, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrRegistryNotFound
	}
	if err != nil || !perUser {
		return "", err
	}
	if name == "" {
		return "", ErrRegistryInvalid
	}
	return name, nil
}
