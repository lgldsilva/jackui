package auth

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// Two admins disabling each other at the same time must leave one of them.
func TestMutualDisableKeepsOneAdmin(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	a, err := s.CreateUser(ctx, "adm-a", "pw-123456", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateUser(ctx, "adm-b", "pw-123456", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, id := range []int{a, b} {
		wg.Add(1)
		go func(i, id int) {
			defer wg.Done()
			errs[i] = s.SetStatus(ctx, id, StatusDisabled)
		}(i, id)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrLastAdmin) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d admins were disabled, want exactly 1", ok)
	}
	if err := s.DeleteUser(ctx, a); err != nil && !errors.Is(err, ErrLastAdmin) {
		t.Fatal(err)
	}
}
