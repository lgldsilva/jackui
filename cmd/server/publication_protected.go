package main

import (
	"context"
	"database/sql"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A legacy intent may outlive a cache rewrite that dropped its trackers.
// Check this owner's downloads and the node's shared seed for the same hash.
// A failed lookup leaves the intent resumable and serves no bytes.
type recordedMagnets struct {
	db        *sql.DB
	protected func(string) bool
}

func (m recordedMagnets) check(ctx context.Context, owner int64, hash string) error {
	_, err := m.checked(ctx, owner, hash)
	return err
}

// checked loads the recorded sources once. Keep the permitted magnets for a
// second policy check under the streamer's lock after torrent activation.
func (m recordedMagnets) checked(ctx context.Context, owner int64, hash string) ([]string, error) {
	if owner <= 0 {
		return nil, publicationintent.ErrInvalid
	}
	rows, err := m.db.QueryContext(ctx, `SELECT magnet, active_magnet FROM downloads
		WHERE user_id=$1 AND lower(info_hash)=$2
		UNION SELECT magnet, '' FROM seeds WHERE lower(info_hash)=$2`, owner, strings.ToLower(hash))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var recorded []string
	for rows.Next() {
		var original, active string
		if err := rows.Scan(&original, &active); err != nil {
			return nil, err
		}
		if m.protected(original) || m.protected(active) {
			return nil, publicationintent.ErrProtectedSource
		}
		if original != "" {
			recorded = append(recorded, original)
		}
		if active != "" && active != original {
			recorded = append(recorded, active)
		}
	}
	return recorded, rows.Err()
}
