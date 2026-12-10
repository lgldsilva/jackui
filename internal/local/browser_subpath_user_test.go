package local

import (
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

func TestResolvePathForRefusesAUserNameThatIsNotOneFolder(t *testing.T) {
	root := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "home", Path: root, UserSubpath: true}})
	for _, user := range []string{"..", ".", "a/b", `a\b`, "../x"} {
		if _, err := b.ResolvePathFor("home", "f.txt", user); err == nil {
			t.Errorf("user %q: want an error", user)
		}
	}
	got, err := b.ResolvePathFor("home", "f.txt", "alice")
	if err != nil {
		t.Fatalf("alice: %v", err)
	}
	if want := filepath.Join(root, "alice", "f.txt"); got != want {
		t.Fatalf("alice resolved to %q, want %q", got, want)
	}
}
