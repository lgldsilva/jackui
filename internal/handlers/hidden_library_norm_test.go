package handlers

import (
	"context"
	"encoding/base64"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func localLibHash(mount, path string) string {
	return "local-" + base64.RawURLEncoding.EncodeToString([]byte(`{"mount":"`+mount+`","path":"`+path+`"}`))
}

// A hidden row stored un-normalised (`secret/`, `./other`) hides that folder in
// the local browser, so it must hide it in Continue Watching too; a root-like
// row (`./`) hides nothing there, so it must hide nothing here (#321/#335).
func TestDropHiddenLocalLibrary_NormalisesStoredPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s, fav := newCurtainStreamer(t)
	const uid = 5
	for _, p := range []string{"secret/", "./other", "./", "deep//nested/"} {
		if err := fav.SetLocalPathHidden(context.Background(), uid, "Movies", p, true); err != nil {
			t.Fatalf("hide %q: %v", p, err)
		}
	}
	list := []library.Entry{
		{InfoHash: localLibHash("Movies", "secret/a.mkv"), Name: "trailing slash"},
		{InfoHash: localLibHash("Movies", "other/b.mkv"), Name: "dot prefix"},
		{InfoHash: localLibHash("Movies", "deep/nested/c.mkv"), Name: "double slash"},
		{InfoHash: localLibHash("Movies", "./pub/../secret/d.mkv"), Name: "unclean entry path"},
		{InfoHash: localLibHash("Movies", "pub/e.mkv"), Name: "public"},
		{InfoHash: localLibHash("Shows", "secret/f.mkv"), Name: "other mount"},
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/library", nil)

	got, err := dropHiddenLocalLibrary(c, s, list, uid)
	if err != nil {
		t.Fatal(err)
	}

	names := map[string]bool{}
	for _, e := range got {
		names[e.Name] = true
	}
	if len(got) != 2 || !names["public"] || !names["other mount"] {
		t.Fatalf("want only [public, other mount] visible, got %+v", got)
	}
}

func TestHiddenLocalByMount(t *testing.T) {
	if got := hiddenLocalByMount(nil); len(got) != 0 {
		t.Fatalf("nil paths: %v", got)
	}
	got := hiddenLocalByMount([]streamer.HiddenLocalPath{
		{Mount: "M", Path: "secret/"}, {Mount: "M", Path: "./a//b"},
		{Mount: "M", Path: "./"}, {Mount: "M", Path: "/"}, {Mount: "M", Path: ""},
		{Mount: "R", Path: "."},
	})
	want := map[string]bool{"secret": true, "a/b": true}
	if len(got) != 1 || len(got["M"]) != len(want) {
		t.Fatalf("hiddenLocalByMount = %v, want only M:%v (root-like rows dropped)", got, want)
	}
	for k := range want {
		if !got["M"][k] {
			t.Errorf("missing %q in %v", k, got["M"])
		}
	}
}
