package transmissionrpc

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func TestTorrentFieldSet(t *testing.T) {
	t.Run("explicit list keeps strings and drops other types", func(t *testing.T) {
		got := torrentFieldSet(map[string]interface{}{"fields": []interface{}{"id", 42, "name", nil}})
		if len(got) != 2 || !got["id"] || !got["name"] {
			t.Fatalf("fields = %v, want {id,name}", got)
		}
	})
	t.Run("missing or empty list falls back to the default set", func(t *testing.T) {
		for _, raw := range []interface{}{nil, []interface{}{}, []interface{}{7}, "id"} {
			got := torrentFieldSet(map[string]interface{}{"fields": raw})
			if len(got) != len(defaultTorrentFields) {
				t.Fatalf("raw=%v: %d fields, want the %d defaults", raw, len(got), len(defaultTorrentFields))
			}
			for _, f := range defaultTorrentFields {
				if !got[f] {
					t.Fatalf("raw=%v: default field %q missing", raw, f)
				}
			}
		}
	})
}

func TestScopeRowsForCaller(t *testing.T) {
	all := []downloads.Download{
		{ID: 1, UserID: 1},
		{ID: 2, UserID: 2},
		{ID: 3, UserID: 1},
	}
	if got := scopeRowsForCaller(all, rpcIdentity{userID: 9, admin: true}); len(got) != 3 {
		t.Fatalf("admin sees %d rows, want all 3", len(got))
	}
	got := scopeRowsForCaller(all, rpcIdentity{userID: 1})
	if len(got) != 2 || got[0].ID != 1 || got[1].ID != 3 {
		t.Fatalf("user 1 sees %+v, want ids 1 and 3", got)
	}
	if got := scopeRowsForCaller(all, rpcIdentity{userID: 5}); len(got) != 0 {
		t.Fatalf("unknown user sees %d rows, want none", len(got))
	}
}

// error and errorString must agree: a row the disk paused reports a local
// error, a user pause and a running row report none.
func TestTorrentFields_ErrorFollowsStatus(t *testing.T) {
	for _, c := range []struct {
		status, msg string
		want        int
	}{
		{downloads.StatusFailed, "no files", 1},
		{downloads.StatusPaused, "disk full: /dl", 1},
		{downloads.StatusPaused, "write error: input/output error", 1},
		{downloads.StatusPaused, "timeout waiting for metadata", 0}, // left by an older failure
		{downloads.StatusPaused, "", 0},
		{downloads.StatusDownloading, "", 0},
	} {
		got := map[string]interface{}{}
		v := torrentView{d: downloads.Download{Status: c.status, Error: c.msg}}
		coreTorrentField(got, "error", v)
		coreTorrentField(got, "errorString", v)
		if got["error"] != c.want || got["errorString"] != c.msg {
			t.Errorf("%s %q → %v %v", c.status, c.msg, got["error"], got["errorString"])
		}
	}
}
