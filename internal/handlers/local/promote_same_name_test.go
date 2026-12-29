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

// An ordinary user cannot place, rename or take a file outside the folders the
// server was given, whatever is typed.
func TestMoves_OrdinaryUserStaysInside(t *testing.T) {
	const mount = "Meus downloads"
	type fixture struct{ root, src, shared, outside string }
	link := func(t *testing.T, target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	promote := func(req localPromoteReq) func(*testing.T, fixture) (string, any) {
		return func(*testing.T, fixture) (string, any) { return "/promote", req }
	}
	override := func(to string) func(*testing.T, fixture) (string, any) {
		return promote(localPromoteReq{Paths: []string{"movie.mkv"}, Overrides: map[string]string{"movie.mkv": to}})
	}
	rename := func(path, to string) func(*testing.T, fixture) (string, any) {
		return func(*testing.T, fixture) (string, any) {
			return "/rename", renameEntryReq{Mount: mount, Path: path, NewName: to}
		}
	}
	for name, ask := range map[string]func(*testing.T, fixture) (string, any){
		"promote, override ..":         override("../outside/x.mkv"),
		"promote, override .*.":        override(".*./outside/x.mkv"),
		"promote, override deep .?.":   override("a/.?./.<./outside/x.mkv"),
		"promote, override backslash":  override(`..\outside\x.mkv`),
		"promote, subfolder ..":        promote(localPromoteReq{Paths: []string{"movie.mkv"}, TargetSubdir: "../outside"}),
		"promote, subfolder hidden ..": promote(localPromoteReq{Paths: []string{"movie.mkv"}, TargetSubdir: "a/../../outside"}),
		"promote, source ..":           promote(localPromoteReq{Paths: []string{"../outside/secret.mkv"}}),
		"promote, base of one's choice": func(_ *testing.T, f fixture) (string, any) {
			return "/promote", localPromoteReq{Paths: []string{"movie.mkv"}, TargetBase: f.outside}
		},
		"promote, source through a link": func(t *testing.T, f fixture) (string, any) {
			link(t, f.outside, filepath.Join(f.src, "l"))
			return "/promote", localPromoteReq{Paths: []string{"l/secret.mkv"}}
		},
		"promote, source is a link": func(t *testing.T, f fixture) (string, any) {
			link(t, filepath.Join(f.outside, "secret.mkv"), filepath.Join(f.src, "l.mkv"))
			return "/promote", localPromoteReq{Paths: []string{"l.mkv"}}
		},
		"promote, link in the destination": func(t *testing.T, f fixture) (string, any) {
			link(t, f.outside, filepath.Join(f.shared, "l"))
			return "/promote", localPromoteReq{Paths: []string{"movie.mkv"}, TargetSubdir: "l"}
		},
		"promote, override through a link": func(t *testing.T, f fixture) (string, any) {
			link(t, f.outside, filepath.Join(f.shared, "l"))
			return "/promote", localPromoteReq{Paths: []string{"movie.mkv"}, Overrides: map[string]string{"movie.mkv": "l/x.mkv"}}
		},
		"rename to ..":        rename("movie.mkv", "../outside/x.mkv"),
		"rename to a parent":  rename("movie.mkv", ".."),
		"rename, source ..":   rename("../outside/secret.mkv", "x.mkv"),
		"rename to .*./x.mkv": rename("movie.mkv", ".*./x.mkv"),
		"rename to .*.":       rename("movie.mkv", ".*."),
		"rename through a link": func(t *testing.T, f fixture) (string, any) {
			link(t, f.outside, filepath.Join(f.src, "l"))
			return "/rename", renameEntryReq{Mount: mount, Path: "l/secret.mkv", NewName: "x.mkv"}
		},
		"rename onto a link": func(t *testing.T, f fixture) (string, any) {
			link(t, filepath.Join(f.outside, "x.mkv"), filepath.Join(f.src, "l.mkv"))
			return "/rename", renameEntryReq{Mount: mount, Path: "movie.mkv", NewName: "l.mkv"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			f := fixture{root, filepath.Join(root, "src"), filepath.Join(root, "shared"), filepath.Join(root, "outside")}
			secret := filepath.Join(f.outside, "secret.mkv")
			writeFile(t, filepath.Join(f.src, "movie.mkv"), []byte("mine"))
			writeFile(t, secret, []byte("secret"))
			if err := os.Mkdir(f.shared, 0o755); err != nil {
				t.Fatal(err)
			}
			b := lb.NewBrowser([]config.ExternalMount{{Name: mount, Path: f.src}})
			gin.SetMode(gin.TestMode)
			r := gin.New()
			r.Use(func(c *gin.Context) { setAuth(c, 1, false) })
			r.POST("/promote", LocalPromote(LocalPromoteDeps{Browser: b, SharedDir: f.shared}))
			r.POST("/rename", LocalRename(b, nil, nil))
			path, body := ask(t, f)
			if p, ok := body.(localPromoteReq); ok {
				p.Mount = mount
				body = p
			}
			w := postJSON(t, r, path, body)
			t.Logf("%d %s", w.Code, w.Body.String())
			readAll(t, map[string]string{secret: "secret"})
			for dir, want := range map[string]int{f.outside: 1, f.root: 3} {
				if got, err := os.ReadDir(dir); err != nil || len(got) != want {
					t.Errorf("%s holds %v, %v", dir, got, err)
				}
			}
			if _, err := os.Stat(filepath.Join(f.shared, "secret.mkv")); err == nil {
				t.Error("a file from outside was brought in")
			}
		})
	}
}
