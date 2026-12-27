package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCancelledRequestsSkipPasswordHashing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// bcrypt rejects overlong input before doing any work. The cancellation
	// must win even over this immediate error, without relying on CPU speed.
	password := strings.Repeat("x", 73)
	store := &Store{}
	_, create := store.CreateUser(ctx, "user", password, RoleUser)
	_, full := store.CreateUserFull(ctx, "user", "", password, RoleUser, StatusActive)
	_, invited := store.CreateUserWithInvite(ctx, "invite", "user", "", password, RoleUser)
	for name, err := range map[string]error{
		"create": create, "full": full, "invited": invited,
		"set": store.SetPassword(ctx, 1, password),
	} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: expected cancellation before bcrypt, got %v", name, err)
		}
	}
}
