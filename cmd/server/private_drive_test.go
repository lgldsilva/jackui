package main

import (
	"archive/zip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// contentReads are the routes that turn a mount and a path into names or bytes.
// TestPrivateDriveRoutes fails when the router has one that is not here.
var contentReads = []string{
	"/local/list", "/local/walk", "/local/file", "/local/thumb", "/local/transcode", "/local/transfer-status", "/local/play",
	"/local/probe", "/local/sidecars", "/local/sidecar", "/local/subtrack", "/local/audio/meta", "/local/audio/cover",
	"/local/hls/index.m3u8", "/local/hls/seg", "/local/duplicates", "/local/cache/status", "/local/hidden", "/local/mounts",
	"/preview/archive", "/preview/archive/entry", "/preview/comic", "/preview/comic/page", "/preview/epub", "/preview/epub/chapter", "/preview/epub/res",
}

// personalReads stay closed to an administrator's ?user=.
var personalReads = []string{"/local/duplicates", "/local/cache/status", "/local/hidden", "/local/mounts"}

func writePrivate(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "ana", "Films")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"SECRET.mp4", "SECRET.srt", "SECRET.mp3"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("1\n00:00:01,000 --> 00:00:02,000\nSECRET\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	z, err := os.Create(filepath.Join(dir, "SECRET.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = z.Close() }()
	zw := zip.NewWriter(z)
	if _, err := zw.Create("SECRET.jpg"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	privateroots.Default.Replace([]string{root})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
}

func readURL(route, mount, path, user string) string {
	q := url.Values{"mount": {mount}, "path": {path}, "name": {"SECRET.srt"}, "entry": {"SECRET.jpg"}, "page": {"0"}, "seg": {"seg_00000.ts"}, "track": {"0"}}
	if user != "" {
		q.Set("user", user)
	}
	return route + "?" + q.Encode()
}

// every asks each route for ana's files in each wrong way.
func every(ask func(target string)) {
	for _, route := range contentReads {
		for _, file := range []string{"", "Films", "Films/SECRET.mp4", "Films/SECRET.mp3", "Films/SECRET.zip"} {
			ask(readURL(route, "Private", file, "ana"))
			ask(readURL(route, "Private", "../ana/"+file, ""))
			ask(readURL(route, "Parent", "PRIV/ana/"+file, ""))
			ask(readURL(route, "Parent", "PRIV/ana/"+file, "ana"))
		}
	}
}

// leaks reports whether body tells more than the names the request itself gave
// (an error repeats them).
func leaks(target, body string) bool {
	if u, err := url.Parse(target); err == nil {
		for _, asked := range []string{"path", "name"} {
			body = strings.ReplaceAll(body, u.Query().Get(asked), "")
		}
	}
	return strings.Contains(body, "SECRET")
}

func TestPrivateDriveRoutes(t *testing.T) {
	var base string
	e := newActiveEnv(t, func(deps *appDeps) {
		mgr, err := transcode.NewHLSManager(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		deps.hlsMgr = mgr
		private := deps.localBrowser.Config()[1]
		base = filepath.Base(private.Path)
		deps.localBrowser.SetMounts([]config.ExternalMount{private, {Name: "Parent", Path: filepath.Dir(private.Path)}})
		writePrivate(t, private.Path)
		for _, r := range setupRouter(deps).Routes() {
			route, api := strings.CutPrefix(r.Path, "/api")
			local := strings.HasPrefix(route, "/local/") || strings.HasPrefix(route, "/preview/")
			if api && local && r.Method == "GET" && !strings.Contains(route, "subtitles/auto") && !slices.Contains(contentReads, route) {
				t.Errorf("GET %s is new: decide who may read a private folder with it", route)
			}
		}
	})
	denied := func(t *testing.T) {
		every(func(target string) {
			target = strings.ReplaceAll(target, "PRIV", base)
			code, body := e.do(t, call{"bia", "GET", "/api" + target, ""})
			if leaks(target, body) {
				t.Errorf("bia GET %s: %d %.200s", target, code, body)
			}
		})
	}
	t.Run("policy off", denied)
	e.activate(t)
	t.Run("policy on", denied)
	t.Run("administrator", func(t *testing.T) {
		for _, route := range contentReads {
			code, body := e.do(t, call{"root", "GET", "/api" + readURL(route, "Private", "Films/SECRET.mp4", "ana"), ""})
			if want := slices.Contains(personalReads, route); (code == 403) != want {
				t.Errorf("GET %s: %d %.200s, want 403 = %v", route, code, body, want)
			}
		}
		if body := e.want(t, call{"root", "GET", "/api" + readURL("/preview/archive", "Private", "Films/SECRET.zip", "ana"), ""}, 200); !strings.Contains(body, "SECRET.jpg") {
			t.Errorf("archive: %s", body)
		}
	})
	if body := e.want(t, call{"ana", "GET", "/api/local/file?mount=Private&path=Films/SECRET.srt", ""}, 200); !strings.Contains(body, "SECRET") {
		t.Errorf("ana's own file: %s", body)
	}
}

// The edge serves its own mounts by the same rules.
func TestPrivateDriveOnTheEdge(t *testing.T) {
	f := newEdgeDrive(t)
	writePrivate(t, f.root)
	f.lib.UserSubpath, f.lib.AllowedUsers = true, []string{"ana", "bia", "admin"}
	f.publish()
	if got := f.expect("ana", "GET", "/local/file?mount=Drive&path=Films/SECRET.srt", 200, false); !strings.Contains(got, "SECRET") {
		t.Errorf("ana's own file: %s", got)
	}
	if got := f.expect("admin", "GET", "/local/list?mount=Drive&path=Films&user=ana", 200, false); !strings.Contains(got, "SECRET.mp4") {
		t.Errorf("administrator: %s", got)
	}
	denied := func(when string) {
		every(func(target string) {
			target = strings.ReplaceAll(strings.ReplaceAll(target, "mount=Private", "mount=Drive"), "mount=Parent", "mount=Drive")
			w, _ := f.do("bia", "GET", target, "")
			if leaks(target, w.Body.String()) {
				t.Errorf("%s: bia GET %s: %d %.200s", when, target, w.Code, w.Body)
			}
		})
	}
	denied("split by user")
	f.lib.UserSubpath = false // the primary forgot the split
	f.publish()
	denied("shown whole")
	if w, _ := f.do("ana", "GET", "/local/list?mount=Drive", ""); strings.Contains(w.Body.String(), "ana") {
		t.Errorf("a private root shown whole: %d %s", w.Code, w.Body)
	}
}
