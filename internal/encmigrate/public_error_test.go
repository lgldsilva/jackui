package encmigrate

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestPublicSummaryNeverEchoesTheCause(t *testing.T) {
	leak := errors.New("open /srv/media/secret.mkv: permission denied")
	joined := errors.Join(
		&fileError{rel: "a/one.mkv", err: leak},
		&fileError{rel: "b/two.mkv", err: leak},
		errors.New("adopt: /srv/media/dir: busy"),
	)
	got := PublicSummary(joined)
	if got != "2 file(s) could not be migrated (first: a/one.mkv); see the server log" {
		t.Fatalf("summary = %q", got)
	}
	if strings.Contains(got, "/srv") || strings.Contains(PublicSummary(leak), "/srv") {
		t.Fatalf("summary leaked the cause: %q", got)
	}
	if PublicSummary(nil) != "" {
		t.Fatal("nil error has a summary")
	}
	if !errors.Is(joined, leak) || !strings.Contains(joined.Error(), "a/one.mkv: open /srv") {
		t.Fatal("the full error must stay available for the server log")
	}
}

func TestPublicSummaryBoundsTheFileName(t *testing.T) {
	long := strings.Repeat("é", 500)
	got := PublicSummary(fmt.Errorf("run: %w", errors.Join(&fileError{rel: long, err: errors.ErrUnsupported})))
	if !strings.Contains(got, "1 file(s)") || len([]rune(got)) > maxPublicRel+100 {
		t.Fatalf("summary = %q (%d runes)", got, len([]rune(got)))
	}
}
