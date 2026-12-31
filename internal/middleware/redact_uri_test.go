package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// RedactURI masks the WHOLE value of every credential query parameter, up to
// the next '&': the free-text pattern stops at quotes and brackets, which a
// request target may carry unescaped (#321).
func TestRedactURI(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"no query", "/api/library", "/api/library"},
		{"empty query", "/x?", "/x?"},
		{"plain params kept", "/x?q=matrix&page=2", "/x?q=matrix&page=2"},
		{"url", "/api/convert/torrent-to-magnet?url=http%3A%2F%2Fh%2Fdl%3Fapikey%3DK", "/api/convert/torrent-to-magnet?url=REDACTED"},
		{"quote in value", `/api/convert/torrent-to-magnet?url=http://h/dl"SECRET`, "/api/convert/torrent-to-magnet?url=REDACTED"},
		{"bracket in value", "/x?apikey=a]SECRET&q=1", "/x?apikey=REDACTED&q=1"},
		{"brace in value", "/x?passkey=a}SECRET", "/x?passkey=REDACTED"},
		{"apostrophe in value", "/x?url=a'SECRET", "/x?url=REDACTED"},
		{"upper-case name", "/x?URL=SECRET&ApiKey=SECRET&PASSKEY=SECRET", "/x?URL=REDACTED&ApiKey=REDACTED&PASSKEY=REDACTED"},
		{"repeated name", "/x?url=SECRET1&q=a&url=SECRET2", "/x?url=REDACTED&q=a&url=REDACTED"},
		{"encoded name", "/x?%75rl=SECRET", "/x?%75rl=REDACTED"},
		{"token and magnet", "/x?token=SECRET&magnet=SECRET", "/x?token=REDACTED&magnet=REDACTED"},
		{"name without value", "/x?url&q=1", "/x?url&q=1"},
		{"empty value", "/x?url=&q=1", "/x?url=REDACTED&q=1"},
		{"undecodable name falls back to pattern", "/x?%zz=1&apikey=SECRET", "/x?%zz=1&apikey=REDACTED"},
		{"credential nested in another value", `/x?q=a"apikey=SECRET`, `/x?q=a"apikey=REDACTED`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := RedactURI(c.in)
			if got != c.want {
				t.Errorf("RedactURI(%q) = %q, want %q", c.in, got, c.want)
			}
			if strings.Contains(got, "SECRET") {
				t.Errorf("RedactURI(%q) leaks: %q", c.in, got)
			}
		})
	}
}

func TestSlogAccessLogRedactsWholeCredentialValue(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	r := gin.New()
	r.Use(SlogAccessLog(slog.New(slog.NewJSONHandler(&buf, nil)), nil))
	r.GET("/api/convert/torrent-to-magnet", func(c *gin.Context) { c.Status(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, `/api/convert/torrent-to-magnet?URL=http://h/dl"SECRET&url=x]SECRET2`, nil)
	r.ServeHTTP(httptest.NewRecorder(), req)
	recs := jsonRecords(t, &buf)
	if len(recs) != 1 || recs[0]["path"] != "/api/convert/torrent-to-magnet?URL=REDACTED&url=REDACTED" {
		t.Fatalf("access log path not fully redacted: %v", recs)
	}
}

func TestRedactingLogFormatterRedactsWholeCredentialValue(t *testing.T) {
	line := RedactingLogFormatter(gin.LogFormatterParams{
		Method: "GET",
		Path:   `/api/convert/torrent-to-magnet?url=http://h/dl"SECRET`,
	})
	if strings.Contains(line, "SECRET") {
		t.Fatalf("text access log leaks the fetch URL: %s", line)
	}
}

// gin builds LogFormatterParams.Path from the DECODED path, so a %3F in the
// path becomes a literal '?' ahead of the real query; the formatter must
// redact the escaped request URI instead.
func TestRedactingLogFormatterUsesEscapedRequestURI(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, `/x%3F?url=http://idx/dl"SECRET`, nil)
	line := RedactingLogFormatter(gin.LogFormatterParams{
		Request: req,
		Method:  "GET",
		Path:    req.URL.Path + "?" + req.URL.RawQuery,
	})
	if strings.Contains(line, "SECRET") {
		t.Fatalf("text access log leaks through an encoded '?' in the path: %s", line)
	}
}

// spaFallback rewrites URL.Path to "/" during c.Next(); the text access log
// must still show what gin captured before the handler ran.
func TestRedactingLogFormatterKeepsOriginalPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var buf bytes.Buffer
	r := gin.New()
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Formatter: RedactingLogFormatter, Output: &buf}))
	r.NoRoute(func(c *gin.Context) {
		c.Request.URL.Path = "/"
		c.Status(http.StatusOK)
	})
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, `/library%3Fdeep?q=x&url=a"SECRET`, nil))
	line := buf.String()
	if !strings.Contains(line, `/library%3Fdeep?q=x&url=REDACTED`) || strings.Contains(line, "SECRET") {
		t.Fatalf("text access log should keep the original escaped path and redact the query: %s", line)
	}
}

// Marking a request as private in the log would tell which files were played
// privately, and by whom.
func TestAccessLogsNeverMarkPrivatePlayback(t *testing.T) {
	for in, want := range map[string]string{
		"/api/stream/abc/0?token=SECRET&incognito=1":     "/api/stream/abc/0?token=REDACTED",
		"/api/stream/abc/0?incognito=1":                  "/api/stream/abc/0",
		"/api/stream/abc/0?a=1&%49ncognito=true&b=2":     "/api/stream/abc/0?a=1&b=2",
		"/api/stream/abc/0?incognito":                    "/api/stream/abc/0",
		"/api/stream/abc/0?a=1&incognito=1&incognito=on": "/api/stream/abc/0?a=1",
	} {
		if got := RedactURI(in); got != want {
			t.Errorf("RedactURI(%q) = %q, want %q", in, got, want)
		}
	}
	gin.SetMode(gin.TestMode)
	var text, structured bytes.Buffer
	r := gin.New()
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Formatter: RedactingLogFormatter, Output: &text}))
	r.Use(SlogAccessLog(slog.New(slog.NewJSONHandler(&structured, nil)), nil), Incognito())
	private := false
	r.GET("/api/stream/:hash/:file", func(c *gin.Context) { private = IsIncognito(c) })
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/stream/abc/0?token=SECRET&incognito=1&x=1", nil))
	if !private {
		t.Error("the handler lost the private marker")
	}
	for name, out := range map[string]string{"text": text.String(), "json": structured.String()} {
		if !strings.Contains(out, "/api/stream/abc/0?") || strings.Contains(strings.ToLower(out), "incognito") || strings.Contains(out, "SECRET") {
			t.Errorf("%s log: %s", name, out)
		}
	}
}
