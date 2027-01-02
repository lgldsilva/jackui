package local

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// On a mount split by user, a link does not open someone else's folder, asked
// for by name or by the path that already holds it.
func TestResolve_NoLinkIntoAnotherUsersFolder(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{"ana/mine", "bob/private"} {
		if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for link, to := range map[string]string{"peek": "../bob/private", "own": "mine"} {
		if err := os.Symlink(to, filepath.Join(root, "ana", link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("bob", filepath.Join(root, "eve")); err != nil {
		t.Fatal(err)
	}
	split := NewBrowser([]config.ExternalMount{{Name: "m", Path: root, UserSubpath: true}})
	whole := NewBrowser([]config.ExternalMount{{Name: "m", Path: root}})
	for _, c := range []struct {
		name string
		b    *Browser
		path string
		user string
		ok   bool
	}{
		{"another's folder", split, "ana/peek", "", false},
		{"something new in it", split, "ana/peek/new", "", false},
		{"by user", split, "peek", "ana", false},
		{"a whole folder that is another's", split, "eve/private", "", false},
		{"the same, by user", split, "private", "eve", false},
		{"own folder", split, "ana/own", "", true},
		{"the user's folder", split, "ana", "", true},
		{"the root", split, "", "", true},
		{"an ordinary mount", whole, "ana/peek", "", true},
	} {
		if _, err := c.b.ResolvePathFor("m", c.path, c.user); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok = %v", c.name, err, c.ok)
		}
	}
}
