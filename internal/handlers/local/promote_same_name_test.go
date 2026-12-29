package local

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/config"
	lb "github.com/lgldsilva/jackui/internal/local"
)

func readAll(t *testing.T, files map[string]string) {
	t.Helper()
	for path, want := range files {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
}

// Two files of one name for one folder: the second is refused and keeps its
// place, whatever their sizes.
func TestLocalPromote_SameNameKeepsBoth(t *testing.T) {
	src, shared := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(src, "a", "movie.mkv"), []byte("one"))
	writeFile(t, filepath.Join(src, "b", "movie.mkv"), []byte("two"))
	r := promoteRouter(lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: src}}), shared)
	w, resp := postPromote(t, r, localPromoteReq{Mount: "Meus downloads", Paths: []string{"a/movie.mkv", "b/movie.mkv"}})
	if w.Code != http.StatusOK || resp["moved"] != float64(1) || resp["failed"] != float64(1) {
		t.Errorf("status = %d, %s", w.Code, w.Body.String())
	}
	readAll(t, map[string]string{filepath.Join(shared, "movie.mkv"): "one", filepath.Join(src, "b", "movie.mkv"): "two"})
}

// A folder left split by a move that was cut off is still finished by asking again.
func TestLocalPromote_FinishesASplitFolder(t *testing.T) {
	src, shared := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{"1.mkv": "one", "2.mkv": "two"} {
		writeFile(t, filepath.Join(src, "show", name), []byte(body))
	}
	writeFile(t, filepath.Join(shared, "show", "0.mkv"), []byte("zero"))
	writeFile(t, filepath.Join(shared, "show", "1.mkv"), []byte("one"))
	r := promoteRouter(lb.NewBrowser([]config.ExternalMount{{Name: "Meus downloads", Path: src}}), shared)
	if w, _ := postPromote(t, r, localPromoteReq{Mount: "Meus downloads", Paths: []string{"show"}}); w.Code != http.StatusOK {
		t.Fatalf("status = %d, %s", w.Code, w.Body.String())
	}
	dst := filepath.Join(shared, "show")
	readAll(t, map[string]string{filepath.Join(dst, "0.mkv"): "zero", filepath.Join(dst, "1.mkv"): "one", filepath.Join(dst, "2.mkv"): "two"})
	if _, err := os.Stat(filepath.Join(src, "show")); !os.IsNotExist(err) {
		t.Errorf("source: %v", err)
	}
}

// A name taken after LocalRename looked is refused too.
func TestMovePath_RefusesATakenName(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	writeFile(t, src, []byte("one"))
	writeFile(t, dst, []byte("two"))
	st, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := movePath(src, dst, st); err != ErrMoveDestTaken {
		t.Errorf("err = %v", err)
	}
	readAll(t, map[string]string{src: "one", dst: "two"})
}

// The scratch file of a copy never lands on a file of the user.
func TestCopy_LeavesTheUsersPartialFileAlone(t *testing.T) {
	src, dst := filepath.Join(t.TempDir(), "movie.mkv"), filepath.Join(t.TempDir(), "movie.mkv")
	writeFile(t, src, []byte("movie"))
	writeFile(t, dst+".partial", []byte("someone else's"))
	st, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyNew(src, dst, st, nil); err != nil {
		t.Fatal(err)
	}
	readAll(t, map[string]string{dst: "movie", dst + ".partial": "someone else's"})
	if left, _ := os.ReadDir(filepath.Dir(dst)); len(left) != 2 {
		t.Errorf("scratch file left behind: %v", left)
	}
}

// otherDisk is a folder on another filesystem than the test's, or a skipped test.
func otherDisk(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/dev/shm", "jackui-test-")
	if err != nil {
		t.Skipf("no second filesystem: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	probe := filepath.Join(t.TempDir(), "probe")
	writeFile(t, probe, nil)
	if err := os.Rename(probe, filepath.Join(dir, "probe")); err == nil {
		t.Skip("/dev/shm is on the same filesystem")
	}
	return dir
}

const ownMount = "Meus downloads"

// moveFixture has a file beside each root that must stay as it is: from (what the
// user has) and to (the library) are the only places anything may change in.
type moveFixture struct{ from, fromOut, to, toOut string }

type moveCase struct {
	link   func(f moveFixture) (target, name string)
	path   string // route
	body   func(f moveFixture) any
	status int
	lands  func(f moveFixture) string // the file that must be there afterwards
}

func promoteCase(status int, lands string, req localPromoteReq) moveCase {
	req.Mount = ownMount
	if req.Paths == nil {
		req.Paths = []string{"movie.mkv"}
	}
	return moveCase{path: "/promote", status: status, body: func(moveFixture) any { return req }, lands: func(f moveFixture) string {
		if lands == "" {
			return filepath.Join(f.from, "movie.mkv")
		}
		return filepath.Join(f.to, lands)
	}}
}

func renameCase(status int, lands, path, to string) moveCase {
	return moveCase{path: "/rename", status: status, body: func(moveFixture) any { return renameEntryReq{Mount: ownMount, Path: path, NewName: to} },
		lands: func(f moveFixture) string { return filepath.Join(f.from, lands) }}
}

func (c moveCase) withLink(link func(f moveFixture) (target, name string)) moveCase {
	c.link = link
	return c
}

func insideCases() map[string]moveCase {
	override := func(to string) localPromoteReq {
		return localPromoteReq{Overrides: map[string]string{"movie.mkv": to}}
	}
	fromLink := func(f moveFixture) (string, string) { return f.fromOut, filepath.Join(f.from, "l") }
	toLink := func(f moveFixture) (string, string) { return f.toOut, filepath.Join(f.to, "l") }
	ownBase := promoteCase(http.StatusBadRequest, "", localPromoteReq{})
	ownBase.body = func(f moveFixture) any {
		return localPromoteReq{Mount: ownMount, Paths: []string{"movie.mkv"}, TargetBase: f.toOut}
	}
	return map[string]moveCase{
		"promote":                        promoteCase(http.StatusOK, "new/movie.mkv", localPromoteReq{TargetSubdir: "new"}),
		"promote a folder":               promoteCase(http.StatusOK, "new/show/1.mkv", localPromoteReq{Paths: []string{"show"}, TargetSubdir: "new"}),
		"promote, override ..":           promoteCase(http.StatusOK, "movie.mkv", override("../outside/x.mkv")),
		"promote, override .*.":          promoteCase(http.StatusOK, "movie.mkv", override(".*./outside/x.mkv")),
		"promote, override deep .?.":     promoteCase(http.StatusOK, "movie.mkv", override("a/.?./.<./outside/x.mkv")),
		"promote, override backslash":    promoteCase(http.StatusOK, "movie.mkv", override(`..\outside\x.mkv`)),
		"promote, subfolder ..":          promoteCase(http.StatusBadRequest, "", localPromoteReq{TargetSubdir: "../outside"}),
		"promote, subfolder hidden ..":   promoteCase(http.StatusBadRequest, "", localPromoteReq{TargetSubdir: "a/../../outside"}),
		"promote, source ..":             promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{Paths: []string{"../outside/secret.mkv"}}),
		"promote, base of one's choice":  ownBase,
		"promote, source through a link": promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{Paths: []string{"l/secret.mkv"}}).withLink(fromLink),
		"promote, source is a link": promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{Paths: []string{"l.mkv"}}).withLink(func(f moveFixture) (string, string) {
			return filepath.Join(f.fromOut, "secret.mkv"), filepath.Join(f.from, "l.mkv")
		}),
		"promote a link to one's own file": promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{Paths: []string{"l.mkv"}}).withLink(func(f moveFixture) (string, string) {
			return filepath.Join(f.from, "movie.mkv"), filepath.Join(f.from, "l.mkv")
		}),
		"promote, link in the destination":   promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{TargetSubdir: "l"}).withLink(toLink),
		"promote, new folder behind a link":  promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{TargetSubdir: "l/new"}).withLink(toLink),
		"promote a folder, link on the way":  promoteCase(http.StatusUnprocessableEntity, "", localPromoteReq{Paths: []string{"show"}, TargetSubdir: "l"}).withLink(toLink),
		"promote, override through a link":   promoteCase(http.StatusUnprocessableEntity, "", override("l/x.mkv")).withLink(toLink),
		"rename":                             renameCase(http.StatusOK, "x.mkv", "movie.mkv", "x.mkv"),
		"rename to ../":                      renameCase(http.StatusBadRequest, "movie.mkv", "movie.mkv", "../outside/x.mkv"),
		"rename to a parent":                 renameCase(http.StatusBadRequest, "movie.mkv", "movie.mkv", ".."),
		"rename, source ..":                  renameCase(http.StatusBadRequest, "movie.mkv", "../outside/secret.mkv", "x.mkv"),
		"rename to .*./x.mkv":                renameCase(http.StatusBadRequest, "movie.mkv", "movie.mkv", ".*./x.mkv"),
		"rename to .*., a name like another": renameCase(http.StatusOK, ".*.", "movie.mkv", ".*."),
		"rename through a link":              renameCase(http.StatusBadRequest, "movie.mkv", "l/secret.mkv", "x.mkv").withLink(fromLink),
		"rename onto a link": renameCase(http.StatusConflict, "movie.mkv", "movie.mkv", "l.mkv").withLink(func(f moveFixture) (string, string) {
			return filepath.Join(f.fromOut, "x.mkv"), filepath.Join(f.from, "l.mkv")
		}),
	}
}

func (c moveCase) run(t *testing.T, f moveFixture, mount config.ExternalMount) {
	writeFile(t, filepath.Join(f.from, "movie.mkv"), []byte("mine"))
	writeFile(t, filepath.Join(f.from, "show", "1.mkv"), []byte("mine"))
	kept := map[string]string{filepath.Join(f.fromOut, "secret.mkv"): "secret", filepath.Join(f.toOut, "secret.mkv"): "secret"}
	for path, body := range kept {
		writeFile(t, path, []byte(body))
	}
	if err := os.MkdirAll(f.to, 0o755); err != nil {
		t.Fatal(err)
	}
	if c.link != nil {
		if err := os.Symlink(c.link(f)); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	b := lb.NewBrowser([]config.ExternalMount{mount})
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { setAuth(c, 1, false) })
	r.POST("/promote", LocalPromote(LocalPromoteDeps{Browser: b, SharedDir: f.to}))
	r.POST("/rename", LocalRename(b, nil, nil))
	if w := postJSON(t, r, c.path, c.body(f)); w.Code != c.status {
		t.Errorf("status = %d, want %d: %s", w.Code, c.status, w.Body.String())
	}
	kept[c.lands(f)] = "mine"
	readAll(t, kept)
	for _, dir := range []string{f.fromOut, f.toOut, filepath.Dir(f.from), filepath.Dir(f.to)} {
		want := 2 // the root and the folder beside it
		if dir == f.fromOut || dir == f.toOut {
			want = 1
		}
		if got, err := os.ReadDir(dir); err != nil || len(got) != want {
			t.Errorf("%s holds %v, %v", dir, got, err)
		}
	}
}

// An ordinary user cannot place, rename or take a file outside the folders the
// server was given, whatever is typed: in a shared mount, in one split by user (the
// folder beside is another user's) and with the library on another disk.
func TestMoves_OrdinaryUserStaysInside(t *testing.T) {
	for name, c := range insideCases() {
		for _, where := range []string{"shared mount", "mount split by user", "another disk"} {
			t.Run(where+"/"+name, func(t *testing.T) {
				from, to := t.TempDir(), t.TempDir()
				if where == "another disk" {
					to = otherDisk(t)
				}
				f := moveFixture{from: filepath.Join(from, "src"), fromOut: filepath.Join(from, "outside"), to: filepath.Join(to, "shared"), toOut: filepath.Join(to, "outside")}
				mount := config.ExternalMount{Name: ownMount, Path: f.from}
				if where == "mount split by user" {
					// "test" is the user's name, and "outside" in the mount another user's.
					mount.UserSubpath = true
					writeFile(t, filepath.Join(f.from, "outside", "secret.mkv"), []byte("secret"))
					defer readAll(t, map[string]string{filepath.Join(f.from, "outside", "secret.mkv"): "secret"})
					f.from = filepath.Join(f.from, "test")
				}
				c.run(t, f, mount)
			})
		}
	}
}
