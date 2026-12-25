package httpshared

import (
	"fmt"
	"testing"

	"github.com/lgldsilva/jackui/internal/privateroots"
)

func TestTargetStatus(t *testing.T) {
	if got := TargetStatus(fmt.Errorf("x: %w", privateroots.ErrTimeout), 403); got != 503 {
		t.Errorf("timeout = %d, want 503", got)
	}
	if got := TargetStatus(ErrPrivateFolder, 403); got != 403 {
		t.Errorf("refusal = %d, want 403", got)
	}
}
