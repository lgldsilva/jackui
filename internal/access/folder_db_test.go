package access

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

func TestFolderResourcesVersionAndInheritance(t *testing.T) {
	f := newFolders(t)
	f.activate(t)
	const endpoint = "/admin/permissions/resources"
	body := fmt.Sprintf(`{"userId":%d,"mount":"Common","version":0,"rules":[
{"path":"Films","actions":["play"],"deny":true},
{"path":"Films/Trailer","actions":["play"],"deny":false},
{"path":"Films/Hidden","actions":["list"],"deny":true}]}`, f.user)
	f.request(f.user, "PUT", endpoint, body, 403)
	for _, pair := range [][2]string{{"Common", "Private"}, {"Films", "../Films"}, {"play", "root"}, {`"deny":true`, `"deny":null`}, {`"version":0`, `"version":null`}} {
		f.request(f.admin, "PUT", endpoint, strings.Replace(body, pair[0], pair[1], 1), 400)
	}
	saved := f.request(f.admin, "PUT", endpoint, body, 200)
	if got := f.request(f.admin, "GET", endpoint, "", 200); got != "["+saved+"]" || !strings.Contains(got, `"version":1`) {
		t.Fatal(got, saved)
	}
	f.request(f.admin, "PUT", endpoint, body, 409)
	ctx := t.Context()
	if ok, err := f.svc.HasRules(ctx, f.user); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, tc := range []struct {
		uid  int
		p    string
		want bool
	}{{f.user, "Films/Trailer/x.mp4", true}, {f.user, "Films/x.mp4", false}, {f.user2, "Films/x.mp4", true}} {
		if ok, err := f.svc.Allowed(ctx, tc.uid, 0, "Common", tc.p, Play, true); err != nil || ok != tc.want {
			t.Fatal(tc, ok, err)
		}
	}
	for _, p := range []string{"", "Films", "Films/x.mp4"} {
		if ok, err := f.svc.AllowedTree(ctx, f.user, 0, "Common", p, "rename", true); ok || err != nil {
			t.Fatal(p, ok, err)
		}
	}
	checkFolderListings(t, f)
	root := f.mounts[0].Path
	if err := os.Rename(root, root+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if ok, err := f.svc.Allowed(ctx, f.user, 0, "Common", "Films/Trailer/x.mp4", Play, true); err != nil || ok {
		t.Fatal("grant survived root replacement", err)
	}
	f.svc.Browser.SetMounts([]config.ExternalMount{{Name: "Common", Path: t.TempDir()}})
	if ok, err := f.svc.Allowed(ctx, f.user, 0, "Common", "Films/Trailer/x.mp4", Play, true); err != nil || ok {
		t.Fatal(ok, err)
	}
	emptied := fmt.Sprintf(`{"userId":%d,"mount":"Common","version":1,"rules":[]}`, f.user)
	saved = f.request(f.admin, "PUT", endpoint, emptied, 200)
	if got := f.request(f.admin, "GET", endpoint, "", 200); got != "["+saved+"]" || !strings.Contains(got, `"version":2`) {
		t.Fatal(got, saved)
	}
	if ok, err := f.svc.HasRules(ctx, f.user); ok || err != nil {
		t.Fatal(ok, err)
	}
	f.request(f.admin, "PUT", endpoint, body, 409)
}

func checkFolderListings(t *testing.T, f folderFixture) {
	t.Helper()
	ctx := t.Context()
	entries := []local.Entry{{Name: "Hidden", Path: "Films/Hidden/y.mp4", IsPlayable: true}, {Name: "x.mp4", Path: "Films/x.mp4", IsPlayable: true}}
	for _, tree := range []bool{true, false} {
		var got []local.Entry
		var err error
		if tree {
			got, err = f.svc.FilterTree(ctx, f.user, 0, "Common", entries)
		} else {
			got, err = f.svc.FilterLocal(ctx, f.user, 0, "Common", "Films", entries)
		}
		if err != nil || len(got) != 1 || got[0].IsPlayable || !entries[1].IsPlayable {
			t.Fatal(got, err)
		}
	}
}
