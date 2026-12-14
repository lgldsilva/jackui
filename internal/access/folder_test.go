package access

import (
	"github.com/lgldsilva/jackui/internal/local"
	"testing"
)

func TestFolderInheritance(t *testing.T) {
	rules := folderRules{
		{Path: "", Actions: []string{"list", "play"}},
		{Path: "films/private", Actions: []string{"list", "play"}, Deny: true},
		{Path: "films/private/excerpt", Actions: []string{"list", "play"}},
		{Path: "films/private/excerpt", Actions: []string{"play"}, Deny: true},
	}
	for _, tc := range []struct {
		path, action string
		want         bool
	}{
		{"films", "list", true}, {"films/private", "list", false}, {"films/private/a.mp4", "play", false},
		{"films/private2/a.mp4", "play", true}, {"films/private/excerpt", "list", true},
		{"films/private/excerpt/play.mp4", "play", false}, {"films/private", "edit", false},
	} {
		if got := rules.allowed(tc.path, tc.action, false); got != tc.want {
			t.Errorf("%q %s: got %v", tc.path, tc.action, got)
		}
	}
	files := []local.Entry{{Name: "private", IsDir: true}, {Name: "safe.mp4", IsPlayable: true}}
	visible := rules.visible("films", files)
	if len(visible) != 1 || visible[0].Name != "safe.mp4" || files[0].Name != "private" {
		t.Fatalf("unexpected entries %#v", visible)
	}
}
func TestFolderRelativePath(t *testing.T) {
	for _, path := range []string{"../x", "//abc", "ab/../x", "a/./e", "x\\..\\y", "p\x00x", "/etc", "ab//ef", "a/"} {
		if validFolderPath(path) {
			t.Errorf("unexpected valid path %q", path)
		}
	}
	for _, path := range []string{"", "files", "Cinema 1/filmé"} {
		if !validFolderPath(path) {
			t.Errorf("unexpected invalid path %q", path)
		}
	}
}
