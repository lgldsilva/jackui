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
		{"plain params kept", "/x?q=matrix&page=2", "/x?q=REDACTED&page=2"},
		{"search queries masked", "/api/search?q=Ruptura&q=Severance&page=2", "/api/search?q=REDACTED&q=REDACTED&page=2"},
		{"upper and encoded q masked", "/api/search?Q=Ruptura&%71=Severance", "/api/search?Q=REDACTED&%71=REDACTED"},
		{"url", "/api/convert/torrent-to-magnet?url=http%3A%2F%2Fh%2Fdl%3Fapikey%3DK", "/api/convert/torrent-to-magnet?url=REDACTED"},
		{"quote in value", `/api/convert/torrent-to-magnet?url=http://h/dl"SECRET`, "/api/convert/torrent-to-magnet?url=REDACTED"},
		{"bracket in value", "/x?apikey=a]SECRET&q=1", "/x?apikey=REDACTED&q=REDACTED"},
		{"brace in value", "/x?passkey=a}SECRET", "/x?passkey=REDACTED"},
		{"apostrophe in value", "/x?url=a'SECRET", "/x?url=REDACTED"},
		{"upper-case name", "/x?URL=SECRET&ApiKey=SECRET&PASSKEY=SECRET", "/x?URL=REDACTED&ApiKey=REDACTED&PASSKEY=REDACTED"},
		{"repeated name", "/x?url=SECRET1&q=a&url=SECRET2", "/x?url=REDACTED&q=REDACTED&url=REDACTED"},
		{"encoded name", "/x?%75rl=SECRET", "/x?%75rl=REDACTED"},
		{"token and magnet", "/x?token=SECRET&magnet=SECRET", "/x?token=REDACTED&magnet=REDACTED"},
		{"name without value", "/x?url&q=1", "/x?url&q=REDACTED"},
		{"empty value", "/x?url=&q=1", "/x?url=REDACTED&q=REDACTED"},
		{"undecodable name falls back to pattern", "/x?%zz=1&apikey=SECRET", "/x?%zz=1&apikey=REDACTED"},
		{"credential nested in another value", `/x?note=a"apikey=SECRET`, `/x?note=a"apikey=REDACTED`},
		{"manager search masked", "/api/downloads/manager/files?limit=200&search=ruptura", "/api/downloads/manager/files?limit=200&search=REDACTED"},
		{"upper and encoded search masked", "/api/downloads/manager/files?SEARCH=ruptura&%73earch=severance", "/api/downloads/manager/files?SEARCH=REDACTED&%73earch=REDACTED"},
		{"manager cursor masked", "/api/downloads/manager/files?limit=200&cursor=eyJrIjoibG9jYWwiLCJuIjoicnVwdHVyYS5zMDJlMDMuMjAyNS5ta3YiLCJpIjoiMSJ9&search=ruptura", "/api/downloads/manager/files?limit=200&cursor=REDACTED&search=REDACTED"},
		{"upper and encoded cursor masked", "/api/downloads/manager/files?CURSOR=abc&%63ursor=def", "/api/downloads/manager/files?CURSOR=REDACTED&%63ursor=REDACTED"},
		{"free-text lookup params masked", "/api/lyrics?title=Time&artist=Pink+Floyd&album=DSOTM&duration=413", "/api/lyrics?title=REDACTED&artist=REDACTED&album=REDACTED&duration=413"},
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
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, `/library%3Fdeep?page=2&url=a"SECRET`, nil))
	line := buf.String()
	if !strings.Contains(line, `/library%3Fdeep?page=2&url=REDACTED`) || strings.Contains(line, "SECRET") {
		t.Fatalf("text access log should keep the original escaped path and redact the query: %s", line)
	}
}

func TestAccessLogsRedactSearchQuery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, query := range []string{"Ruptura", "Severance"} {
		t.Run("json_"+query, func(t *testing.T) {
			var buf bytes.Buffer
			r := gin.New()
			r.Use(SlogAccessLog(slog.New(slog.NewJSONHandler(&buf, nil)), nil))
			r.GET("/api/search", func(c *gin.Context) { c.Status(http.StatusOK) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/search?q="+query+"&page=2", nil))
			recs := jsonRecords(t, &buf)
			if len(recs) != 1 || recs[0]["path"] != "/api/search?q=REDACTED&page=2" {
				t.Fatalf("JSON access log leaked search query: %v", recs)
			}
			if strings.Contains(buf.String(), query) {
				t.Fatalf("JSON access log contains %q: %s", query, buf.String())
			}
		})
		t.Run("text_"+query, func(t *testing.T) {
			var buf bytes.Buffer
			r := gin.New()
			r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Formatter: RedactingLogFormatter, Output: &buf}))
			r.GET("/api/search", func(c *gin.Context) { c.Status(http.StatusOK) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/search?q="+query+"&page=2", nil))
			line := buf.String()
			if !strings.Contains(line, "/api/search?q=REDACTED&page=2") || strings.Contains(line, query) {
				t.Fatalf("text access log leaked search query %q: %s", query, line)
			}
		})
	}
}

func TestAccessLogsRedactManagerFilesSearch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, query := range []string{"ruptura", "severance"} {
		target := "/api/downloads/manager/files?limit=200&search=" + query
		want := "/api/downloads/manager/files?limit=200&search=REDACTED"
		t.Run("json_"+query, func(t *testing.T) {
			var buf bytes.Buffer
			r := gin.New()
			r.Use(SlogAccessLog(slog.New(slog.NewJSONHandler(&buf, nil)), nil))
			r.GET("/api/downloads/manager/files", func(c *gin.Context) { c.Status(http.StatusOK) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
			recs := jsonRecords(t, &buf)
			if len(recs) != 1 || recs[0]["path"] != want {
				t.Fatalf("JSON access log leaked manager search: %v", recs)
			}
			if strings.Contains(buf.String(), query) {
				t.Fatalf("JSON access log contains %q: %s", query, buf.String())
			}
		})
		t.Run("text_"+query, func(t *testing.T) {
			var buf bytes.Buffer
			r := gin.New()
			r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Formatter: RedactingLogFormatter, Output: &buf}))
			r.GET("/api/downloads/manager/files", func(c *gin.Context) { c.Status(http.StatusOK) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
			line := buf.String()
			if !strings.Contains(line, want) || strings.Contains(line, query) {
				t.Fatalf("text access log leaked manager search %q: %s", query, line)
			}
		})
	}
}

func TestAccessLogsRedactManagerFilesCursor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Base64URL JSON matching managerCursorKey: {"k":"local","n":"ruptura.s02e03.2025.mkv","i":"id-1"}
	cursor := "eyJrIjoibG9jYWwiLCJuIjoicnVwdHVyYS5zMDJlMDMuMjAyNS5ta3YiLCJpIjoiaWQtMSJ9"
	target := "/api/downloads/manager/files?limit=200&cursor=" + cursor + "&search=ruptura"
	want := "/api/downloads/manager/files?limit=200&cursor=REDACTED&search=REDACTED"
	t.Run("json_second_page", func(t *testing.T) {
		var buf bytes.Buffer
		var gotCursor, gotSearch string
		r := gin.New()
		r.Use(SlogAccessLog(slog.New(slog.NewJSONHandler(&buf, nil)), nil))
		r.GET("/api/downloads/manager/files", func(c *gin.Context) {
			gotCursor = c.Query("cursor")
			gotSearch = c.Query("search")
			c.Status(http.StatusOK)
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
		if gotCursor != cursor || gotSearch != "ruptura" {
			t.Fatalf("handler query mutated: cursor=%q search=%q", gotCursor, gotSearch)
		}
		recs := jsonRecords(t, &buf)
		if len(recs) != 1 || recs[0]["path"] != want {
			t.Fatalf("JSON access log leaked manager cursor: %v", recs)
		}
		if strings.Contains(buf.String(), cursor) || strings.Contains(buf.String(), "ruptura") {
			t.Fatalf("JSON access log contains sensitive value: %s", buf.String())
		}
	})
	t.Run("text_second_page", func(t *testing.T) {
		var buf bytes.Buffer
		var gotCursor, gotSearch string
		r := gin.New()
		r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Formatter: RedactingLogFormatter, Output: &buf}))
		r.GET("/api/downloads/manager/files", func(c *gin.Context) {
			gotCursor = c.Query("cursor")
			gotSearch = c.Query("search")
			c.Status(http.StatusOK)
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
		if gotCursor != cursor || gotSearch != "ruptura" {
			t.Fatalf("handler query mutated: cursor=%q search=%q", gotCursor, gotSearch)
		}
		line := buf.String()
		if !strings.Contains(line, want) || strings.Contains(line, cursor) || strings.Contains(line, "ruptura") {
			t.Fatalf("text access log leaked manager cursor: %s", line)
		}
	})
}

func TestAccessLogsRedactFreeTextLookupParams(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name, route, target, want string
		leaks                     []string
	}{
		{
			name: "downloads_filtered", route: "/api/downloads/filtered",
			target: "/api/downloads/filtered?search=ruptura&status=completed",
			want:   "/api/downloads/filtered?search=REDACTED&status=completed",
			leaks:  []string{"ruptura"},
		},
		{
			name: "tmdb_match", route: "/api/tmdb/match",
			target: "/api/tmdb/match?title=Ruptura",
			want:   "/api/tmdb/match?title=REDACTED",
			leaks:  []string{"Ruptura"},
		},
		{
			name: "classify", route: "/api/classify",
			target: "/api/classify?title=Severance",
			want:   "/api/classify?title=REDACTED",
			leaks:  []string{"Severance"},
		},
		{
			name: "lyrics", route: "/api/lyrics",
			target: "/api/lyrics?title=Time&artist=Pink+Floyd&album=DSOTM&duration=413",
			want:   "/api/lyrics?title=REDACTED&artist=REDACTED&album=REDACTED&duration=413",
			leaks:  []string{"Time", "Pink", "Floyd", "DSOTM"},
		},
	}
	for _, tc := range cases {
		t.Run("json_"+tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := gin.New()
			r.Use(SlogAccessLog(slog.New(slog.NewJSONHandler(&buf, nil)), nil))
			r.GET(tc.route, func(c *gin.Context) { c.Status(http.StatusOK) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, tc.target, nil))
			recs := jsonRecords(t, &buf)
			if len(recs) != 1 || recs[0]["path"] != tc.want {
				t.Fatalf("JSON access log path = %v, want %q", recs, tc.want)
			}
			for _, leak := range tc.leaks {
				if strings.Contains(buf.String(), leak) {
					t.Fatalf("JSON access log leaked %q: %s", leak, buf.String())
				}
			}
		})
		t.Run("text_"+tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			r := gin.New()
			r.Use(gin.LoggerWithConfig(gin.LoggerConfig{Formatter: RedactingLogFormatter, Output: &buf}))
			r.GET(tc.route, func(c *gin.Context) { c.Status(http.StatusOK) })
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, tc.target, nil))
			line := buf.String()
			if !strings.Contains(line, tc.want) {
				t.Fatalf("text access log missing %q: %s", tc.want, line)
			}
			for _, leak := range tc.leaks {
				if strings.Contains(line, leak) {
					t.Fatalf("text access log leaked %q: %s", leak, line)
				}
			}
		})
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
