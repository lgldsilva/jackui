package downloads

import (
	"context"
	"testing"
)

// A frozen or renamed path inside the shared *arr tree is still an *arr write:
// asked as a private destination it would be refused and the download never
// finalized.
func TestPathAllowedKnowsTheArrTree(t *testing.T) {
	var arr bool
	w := &Worker{sharedDir: "/srv/shared", downloadAllowed: func(_ context.Context, _ int, _, _ string, a bool) bool {
		arr = a
		return true
	}}
	cases := []struct {
		name string
		d    Download
		path string
		want bool
	}{
		{"arr row in the tree", Download{Source: SourceArr}, "/srv/shared/tv/Show", true},
		{"arr row elsewhere", Download{Source: SourceArr}, "/srv/private/ana/Show", false},
		{"arr row beside the tree", Download{Source: SourceArr}, "/srv/shared-not/Show", false},
		{"hand-picked destination", Download{Source: SourceArr, DestBase: "/srv/shared"}, "/srv/shared/Show", false},
		{"web download", Download{}, "/srv/shared/tv/Show", false},
	}
	for _, c := range cases {
		w.pathAllowed(t.Context(), c.d, c.path)
		if arr != c.want {
			t.Errorf("%s: arr = %t, want %t", c.name, arr, c.want)
		}
	}
}
