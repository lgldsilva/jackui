package publicationintent

import (
	"context"
	"errors"
	"testing"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// A renewal that fails past the local deadline is a lost intent lease, and
// keeps the renewal's own cause: a node fence (ErrNodeLeaseLost) must still
// read as nodelease.ErrLeaseLost so the worker stops instead of skipping.
func TestRenewalFailurePastTheDeadlineKeepsTheCause(t *testing.T) {
	for _, past := range []bool{true, false} {
		err := renewalFailure(ErrNodeLeaseLost, past)
		if !errors.Is(err, ErrLeaseLost) || !errors.Is(err, nodelease.ErrLeaseLost) {
			t.Fatalf("past=%v err=%v, want ErrLeaseLost AND nodelease.ErrLeaseLost", past, err)
		}
	}
	err := renewalFailure(context.DeadlineExceeded, true)
	if !errors.Is(err, ErrLeaseLost) || errors.Is(err, nodelease.ErrLeaseLost) {
		t.Fatalf("err=%v, want a lost intent lease, not a lost node", err)
	}
}
