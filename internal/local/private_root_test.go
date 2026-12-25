package local

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/privateroots"
)

func TestUserScopedPathRefusesNamesThatAreNotAFolder(t *testing.T) {
	root := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "P", Path: root, UserSubpath: true}, {Name: "Mine", Path: t.TempDir(), UserSubpath: true}})
	if err := os.MkdirAll(filepath.Join(root, "ana", "films"), 0o700); err != nil {
		t.Fatal(err)
	}
	privateroots.Default.Replace([]string{root})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	for _, name := range []string{".", "..", "ana/films", `ana\films`, "a\x00", ""} {
		if abs, err := b.ResolvePath("P", b.UserScopedPath("P", "", name)); err == nil {
			t.Errorf("user %q resolves to %s", name, abs)
		}
		if name == "" {
			continue // JoinPathFor without a user is the mount itself, for internal use
		}
		if abs, err := b.JoinPathFor("P", "x", name); err == nil {
			t.Errorf("user %q joins to %s", name, abs)
		}
	}
	if got := b.UserScopedPath("Mine", "a", ""); got != "a" {
		t.Errorf("without a user, a common per-user mount keeps its path: %q", got)
	}
	if abs, err := b.ResolvePath("P", b.UserScopedPath("P", "films", "ana")); err != nil || abs != filepath.Join(root, "ana/films") {
		t.Errorf("ana: %q, %v", abs, err)
	}
	if !b.IsPrivate("P") || b.IsPrivate("Mine") || b.IsPrivate("missing") {
		t.Error("only P is private")
	}
}

func TestMatchPathForIgnoresPrivacy(t *testing.T) {
	base := t.TempDir()
	b := NewBrowser([]config.ExternalMount{{Name: "Drive", Path: base}})
	privateroots.Default.Replace([]string{filepath.Join(base, "privado")})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	if _, err := b.JoinPathFor("Drive", "privado/ana", ""); !os.IsNotExist(err) {
		t.Errorf("JoinPathFor: %v, want not found", err)
	}
	// A hidden entry that points there keeps naming that folder, not the mount.
	if got, err := b.MatchPathFor("Drive", "privado/ana", ""); err != nil || got != filepath.Join(base, "privado/ana") {
		t.Errorf("MatchPathFor = %q, %v", got, err)
	}
	if _, err := b.MatchPathFor("missing", "x", ""); err == nil {
		t.Error("an unknown mount must fail")
	}
}
