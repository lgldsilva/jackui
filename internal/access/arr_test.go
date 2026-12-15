package access

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

type arrCase struct {
	name      string
	uid       int
	base, sub string
	want      bool
}

func requireArr(t *testing.T, s *Service, cases ...arrCase) {
	t.Helper()
	for _, c := range cases {
		if got := s.DownloadAllowed(t.Context(), c.uid, c.base, c.sub, true); got != c.want {
			t.Errorf("%s: DownloadAllowed(%q, %q) = %t, want %t", c.name, c.base, c.sub, got, c.want)
		}
	}
}

// The *arr tree belongs to everybody: an account that could use the RPC
// session writes there unless a folder that touches it says otherwise.
func TestArrDestinationFollowsTheCommonFolderRules(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	s.DownloadDir = t.TempDir()
	common, private := f.mounts[0].Path, f.mounts[1].Path
	tv, outside := filepath.Join(common, "tv"), t.TempDir()
	f.activate(t)
	requireArr(t, s,
		arrCase{"common mount", f.user, tv, "Show", true},
		arrCase{"outside every mount", f.user, outside, "Show", true},
		arrCase{"guest", f.guest, tv, "Show", false},
		arrCase{"disabled", f.disabled, tv, "Show", false},
		arrCase{"somebody personal folder", f.user, filepath.Join(private, "bia"), "", false},
		arrCase{"the default root of another account", f.user, filepath.Join(s.DownloadDir, "bia"), "Show", false},
		arrCase{"no base", f.user, "", "", false},
		arrCase{"traversal", f.user, tv, "../..", false},
	)
	if s.DownloadAllowed(t.Context(), f.user, tv, "Show", false) {
		t.Error("a hand-picked common destination is still refused")
	}

	if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO resource_permissions(owner_id,user_id,mount,mount_key,path,actions,deny)
		VALUES(0,$1,$2,$3,$4,ARRAY[$5],true)`, f.user, "Common", strings.Repeat("0", 64), "tv/Show/Extras", "create"); err != nil {
		t.Fatal(err)
	}
	requireArr(t, s,
		arrCase{"a deny below the folder", f.user, tv, "Show", false},
		arrCase{"a deny below the category", f.user, tv, "", false},
		arrCase{"a sibling folder", f.user, tv, "Other", true},
		arrCase{"another account", f.user2, tv, "Show", true},
	)
}

// A torrent also writes over what is there: a folder that may not be edited
// takes no *arr download, and neither does a tree holding the personal folders.
func TestArrDestinationNeedsEditAndSitsOutsideTheDownloadRoot(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	s.DownloadDir = filepath.Join(t.TempDir(), "downloads")
	mustMkdir(t, s.DownloadDir)
	tv := filepath.Join(f.mounts[0].Path, "tv")
	f.activate(t)
	requireArr(t, s,
		arrCase{"the download root", f.user, s.DownloadDir, "", false},
		arrCase{"above the download root", f.user, filepath.Dir(s.DownloadDir), "", false},
		arrCase{"a category in it", f.user, s.DownloadDir, "Movies", true},
	)
	if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO resource_permissions(owner_id,user_id,mount,mount_key,path,actions,deny)
		VALUES(0,$1,$2,$3,$4,ARRAY[$5],true)`, f.user, "Common", strings.Repeat("0", 64), "tv/Show", "edit"); err != nil {
		t.Fatal(err)
	}
	requireArr(t, s,
		arrCase{"a folder that may not be edited", f.user, tv, "Show", false},
		arrCase{"a sibling", f.user, tv, "Other", true},
	)
}

// A mount at or below the folder brings its own audience.
func TestArrDestinationRespectsMountAudiences(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	f.activate(t)
	shared := t.TempDir()
	for name, path := range map[string]string{"above": shared, "below": filepath.Join(shared, "tv", "Show", "Extras")} {
		s.Browser.SetMounts([]config.ExternalMount{{Name: "Restricted", Path: path, AllowedUsers: []string{"bia"}}})
		if name == "below" {
			mustMkdir(t, path)
		}
		requireArr(t, s, arrCase{"audience " + name, f.user, filepath.Join(shared, "tv"), "Show", false})
	}
}

func TestArrDestinationRefusesWhoShares(t *testing.T) {
	f := newFolders(t)
	s := f.svc
	f.activate(t)
	if _, err := s.DB.ExecContext(context.Background(), `INSERT INTO shares(owner_id,user_id,mount,path,actions,mount_key)
		VALUES($1,$2,$3,$4,ARRAY[$5],$6)`, f.user, f.user2, "Private", "secret", "list", strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	requireArr(t, s, arrCase{"owner of a share", f.user, f.mounts[0].Path, "Show", false})
}

func mustMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}
