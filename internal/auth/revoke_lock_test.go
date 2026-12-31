package auth

import (
	"context"
	"testing"
	"time"
)

// Rotation locks the user row and then the sessions. A revocation that skips
// the user row takes the same sessions in another order: a deadlock.
func TestRevocationsWaitForTheUserRow(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	id, err := s.CreateUser(ctx, "ana", "secret123", RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	revocations := map[string]func(context.Context) error{
		"all":   func(ctx context.Context) error { return s.RevokeAllSessions(ctx, id) },
		"other": func(ctx context.Context) error { _, err := s.RevokeOtherSessions(ctx, id, "mine"); return err },
	}
	for name, revoke := range revocations {
		t.Run(name, func(t *testing.T) {
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := lockUser(ctx, tx, id); err != nil {
				t.Fatal(err)
			}
			short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
			if revoke(short) == nil {
				t.Fatal("revoked without waiting for the user row")
			}
			_ = tx.Rollback()
			if err := revoke(ctx); err != nil {
				t.Fatalf("after the lock is gone: %v", err)
			}
		})
	}
}
