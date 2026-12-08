package publicationdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// namingDrive records the name of every resumable session Drive is asked
// to open, then hands the request to the regular fake.
func namingDrive(t *testing.T, content []byte) (*Provider, func() []string) {
	t.Helper()
	fake := &fakeDrive{content: content, served: content}
	var mu sync.Mutex
	var names []string
	var srv *httptest.Server
	inner := fake.handler(t, func() string { return srv.URL })
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/files") && r.URL.Query().Get("uploadType") == "resumable" {
			raw, _ := io.ReadAll(r.Body)
			var meta struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(raw, &meta)
			mu.Lock()
			names = append(names, meta.Name)
			mu.Unlock()
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		inner(w, r)
	}))
	t.Cleanup(srv.Close)
	p := &Provider{Client: srv.Client(), BaseURL: srv.URL, UploadURL: srv.URL + "/upload", Token: "fixture-token",
		State: &memoryState{}, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
	return p, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), names...) }
}

// The object gets the display name carried by the context; the operation
// key keeps naming it when there is none (the behaviour before names).
func TestUploadNamesTheObjectWithTheDisplayName(t *testing.T) {
	content := bytes.Repeat([]byte("named upload, "), 64)
	for _, c := range []struct{ ctxName, want string }{
		{"Big Buck Bunny (2008).mkv", "Big Buck Bunny (2008).mkv"},
		{"", "publication-intent:named"},
		{"bad/name.mkv", "publication-intent:named"},
	} {
		p, names := namingDrive(t, content)
		ctx := publicationintent.WithDisplayName(context.Background(), c.ctxName)
		if _, err := p.Upload(ctx, driveAccount, "media", "publication-intent:named", int64(len(content)), bytes.NewReader(content)); err != nil {
			t.Fatalf("name %q: Upload: %v", c.ctxName, err)
		}
		got := names()
		if len(got) == 0 || got[0] != c.want {
			t.Fatalf("name %q: Drive was asked for %v, want %q", c.ctxName, got, c.want)
		}
	}
}
