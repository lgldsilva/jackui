package logging

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"testing"
)

func TestAuditEmitsOneStructuredLine(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	Audit(context.Background(), "share.grant", slog.Int64("actor", 7), slog.String("mount", "Media"))

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("not one JSON line: %v (%q)", err, buf.String())
	}
	if line["msg"] != AuditMessage || line["action"] != "share.grant" || line["mount"] != "Media" || line["actor"] != float64(7) {
		t.Fatalf("unexpected audit line: %v", line)
	}
}

func TestCleanStripsLineBreaks(t *testing.T) {
	if got := Clean("movies\r\n[INFO] forged\x00"); got != "movies[INFO] forged" {
		t.Fatalf("Clean = %q", got)
	}
	if got := Clean("plain"); got != "plain" {
		t.Fatalf("Clean changed a clean value: %q", got)
	}
}
