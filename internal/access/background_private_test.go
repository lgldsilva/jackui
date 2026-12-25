package access

import (
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/privateroots"
)

// A private Drive folder is judged by its own mount alone: a parent mount that
// shuts the owner out never shows the file, so it has no say.
func TestPrivateFolderIsJudgedByItsOwnMount(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	root := f.mounts[1].Path
	f.svc.Browser.SetMounts([]config.ExternalMount{
		{Name: "Parent", Path: filepath.Dir(root), AllowedUsers: []string{"nobody"}},
		{Name: "Private", Path: root, UserSubpath: true},
	})
	ask := func(path string) bool {
		t.Helper()
		ok, err := f.svc.DriveSourceAllowed(t.Context(), f.user, path)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	own, others := filepath.Join(root, "ana", "a.mkv"), filepath.Join(root, "bia", "a.mkv")
	if ask(own) {
		t.Fatal("a common folder keeps being judged by the parent too")
	}
	privateroots.Default.Replace([]string{root})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	if !ask(own) || ask(others) {
		t.Errorf("own = %v, others = %v; want true, false", ask(own), ask(others))
	}
}
