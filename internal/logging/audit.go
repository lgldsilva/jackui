package logging

import (
	"context"
	"log/slog"
	"strings"
)

// AuditMessage is the fixed message of every audit line, so a log pipeline can
// select the security trail with one equality filter.
const AuditMessage = "audit"

// Audit emits one structured audit line (action + attributes) through the
// default slog logger, which carries the request id from ctx when the JSON
// handler is installed. Callers pass identifiers only (user ids, mount names,
// item identities), never key material or content.
func Audit(ctx context.Context, action string, attrs ...slog.Attr) {
	all := make([]slog.Attr, 0, len(attrs)+1)
	all = append(all, slog.String("action", action))
	all = append(all, attrs...)
	slog.Default().LogAttrs(ctx, slog.LevelInfo, AuditMessage, all...)
}

// Clean strips the line breaks a caller-supplied value could use to forge
// extra log lines (CR, LF, NUL), so request-derived identifiers such as a
// mount name are safe to put in a log entry.
func Clean(v string) string {
	v = strings.ReplaceAll(v, "\r", "")
	v = strings.ReplaceAll(v, "\n", "")
	return strings.ReplaceAll(v, "\x00", "")
}
