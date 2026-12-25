package main

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// read is a route that turns a mount and a path into names or bytes, and
// something of ana's it hands out.
type read struct{ route, file, name string }

// privateReads are asked in this order: a segment needs its playlist first.
var privateReads = []read{
	{"/local/list", "", ""}, {"/local/walk", "", ""}, {"/local/file", "/movie.mkv", ""}, {"/local/thumb", "/movie.mkv", ""},
	{"/local/transcode", "/movie.mkv", ""}, {"/local/transfer-status", "/movie.mkv", ""}, {"/local/play", "/movie.mkv", ""},
	{"/local/probe", "/movie.mkv", ""}, {"/local/sidecars", "/movie.mkv", ""}, {"/local/sidecar", "/movie.mkv", "movie.srt"},
	{"/local/subtrack", "/movie.mkv", ""}, {"/local/audio/meta", "/song.mp3", ""}, {"/local/audio/cover", "/song.mp3", ""},
	{"/local/hls/index.m3u8", "/movie.mkv", ""}, {"/local/hls/seg", "/movie.mkv", ""},
	{"/preview/archive", "/pack.zip", ""}, {"/preview/archive/entry", "/pack.zip", "a.txt"},
	{"/preview/comic", "/comic.cbz", ""}, {"/preview/comic/page", "/comic.cbz", "1.jpg"},
	{"/preview/epub", "/book.epub", ""}, {"/preview/epub/chapter", "/book.epub", "c.xhtml"}, {"/preview/epub/res", "/book.epub", "s.css"},
}

// personalReads stay closed to an administrator's ?user=.
var personalReads = []read{{"/local/duplicates", "", ""}, {"/local/cache/status", "/movie.mkv", ""}, {"/local/hidden", "", ""}, {"/local/mounts", "", ""}}

func writePrivate(t *testing.T, root string) {
	t.Helper()
	media := driveMediaDir(t)
	for _, name := range []string{"movie.mkv", "movie.srt", "song.mp3", "pack.zip", "comic.cbz", "book.epub"} {
		copyDriveFile(t, filepath.Join(media, name), filepath.Join(root, "ana", "Films", name))
	}
	privateroots.Default.Replace([]string{root})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
}

// url asks r for a folder's file in a mount.
func (r read) url(mount, folder, user string) string {
	q := url.Values{"mount": {mount}, "path": {folder + r.file}, "name": {r.name}, "seg": {"seg_00000.ts"}, "track": {"2"}}
	if user != "" {
		q.Set("user", user)
	}
	return r.route + "?" + q.Encode()
}

// volatile changes between two equal requests: addresses ffmpeg prints, and the
// free space of a disk in use.
var volatile = regexp.MustCompile(`0x[0-9a-f]+|"freeBytes":\d+`)

type asker func(who, target string) (int, string)

// wantsNothing: asked for ana's files in each wrong way, bia gets the very
// answer of a folder that does not exist. ways are mounts and the prefix that
// leads to the user folders there.
func wantsNothing(t *testing.T, ask asker, ways [][3]string) {
	t.Helper()
	for _, r := range append(personalReads, privateReads...) {
		for _, w := range ways {
			mount, prefix, user := w[0], w[1], w[2]
			answer := func(folder string) (int, string) {
				code, body := ask("bia", r.url(mount, prefix+folder, user))
				return code, volatile.ReplaceAllString(strings.ReplaceAll(body, folder, "FOLDER"), "")
			}
			code, body := answer("Films")
			if none, nothing := answer("Nowhere"); code != none || body != nothing {
				t.Errorf("bia, %s of %q in %s as %q: %d %.150q; a missing folder is %d %.150q", r.route, prefix, mount, user, code, body, none, nothing)
			}
		}
	}
}

func TestPrivateDriveRoutes(t *testing.T) {
	var base string
	e := newActiveEnv(t, func(deps *appDeps) {
		mgr, err := transcode.NewHLSManager(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(mgr.Stop)
		deps.hlsMgr = mgr
		private := deps.localBrowser.Config()[1]
		base = filepath.Base(private.Path)
		deps.localBrowser.SetMounts([]config.ExternalMount{private, {Name: "Parent", Path: filepath.Dir(private.Path)}})
		writePrivate(t, private.Path)
		known := map[string]bool{}
		for _, r := range append(personalReads, privateReads...) {
			known[r.route] = true
		}
		for _, r := range setupRouter(deps).Routes() {
			route, api := strings.CutPrefix(r.Path, "/api")
			local := strings.HasPrefix(route, "/local/") || strings.HasPrefix(route, "/preview/")
			if api && local && r.Method == "GET" && !strings.Contains(route, "subtitles/auto") && !known[route] {
				t.Errorf("GET %s is new: decide who may read a private folder with it", route)
			}
		}
	})
	ask := func(who, target string) (int, string) { return e.do(t, call{who, "GET", "/api" + target, ""}) }
	check := func(t *testing.T) {
		for _, r := range privateReads { // the administrator first: bia must not find the sessions this opens
			if code, body := ask("root", r.url("Private", "Films", "ana")); code != 200 {
				t.Errorf("administrator, %s: %d %.200q", r.route, code, body)
			}
			if code, body := ask("ana", r.url("Private", "Films", "")); code != 200 {
				t.Errorf("ana, %s: %d %.200q", r.route, code, body)
			}
		}
		wantsNothing(t, ask, [][3]string{{"Private", "", "ana"}, {"Private", "../ana/", ""}, {"Parent", base + "/ana/", ""}, {"Parent", base + "/ana/", "ana"}})
	}
	t.Run("policy off", check)
	e.activate(t)
	t.Run("policy on", check)
	for _, r := range personalReads {
		if code, body := ask("root", r.url("Private", "Films", "ana")); code != 403 {
			t.Errorf("administrator, %s: %d %.200q, want 403", r.route, code, body)
		}
	}
}

// The edge serves its own mounts by the same rules.
func TestPrivateDriveOnTheEdge(t *testing.T) {
	f := newEdgeDrive(t)
	writePrivate(t, f.root)
	f.lib.UserSubpath, f.lib.AllowedUsers = true, []string{"ana", "bia", "admin"}
	f.publish()
	for who, user := range map[string]string{"ana": "", "admin": "ana"} {
		for _, r := range []read{{"/local/file", "/movie.mkv", ""}, {"/local/list", "", ""}, {"/preview/archive", "/pack.zip", ""}} {
			f.expect(who, "GET", r.url("Drive", "Films", user), 200, false)
		}
	}
	ask := func(who, target string) (int, string) {
		w, _ := f.do(who, "GET", target, "")
		return w.Code, w.Body.String()
	}
	wantsNothing(t, ask, [][3]string{{"Drive", "", "ana"}, {"Drive", "../ana/", ""}})
	f.lib.UserSubpath = false // the primary forgot the split
	f.publish()
	wantsNothing(t, ask, [][3]string{{"Drive", "ana/", ""}, {"Drive", "ana/", "ana"}})
	if w, _ := f.do("ana", "GET", "/local/list?mount=Drive", ""); strings.Contains(w.Body.String(), "ana") {
		t.Errorf("a private root shown whole: %d %s", w.Code, w.Body)
	}
}
