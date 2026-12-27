package auth

import (
	"context"

	"golang.org/x/crypto/bcrypt"
)

// bcrypt cannot be interrupted. Avoid starting it for a caller that has
// already gone away, before the database operation can observe cancellation.
func hashCredential(ctx context.Context, value string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return bcrypt.GenerateFromPassword([]byte(value), bcrypt.DefaultCost)
}
