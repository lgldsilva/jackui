package watchfolder

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationrequest"
)

func TestDriveDropPublishesTheWholeTorrent(t *testing.T) {
	e := newEnv(t)
	doc, hash := torrentDoc(t, "Big Pack", 2)
	e.drop("drive/Cartoons/pack.torrent", doc)
	e.settle()
	if len(e.drive) != 1 {
		t.Fatalf("drive calls %d", len(e.drive))
	}
	c := e.drive[0]
	if c.user != 1 || !c.req.All || c.req.InfoHash != hash || c.req.Account != "acct" || c.req.Logical != "library" ||
		c.req.TargetNode != "edge-1" || c.req.Subdir != "Cartoons" || len(e.rows()) != 0 {
		t.Fatalf("drive request %+v", c)
	}
	if !e.exists(e.today() + "/pack.torrent") {
		t.Fatal("added Drive item goes to _done")
	}
	if n := e.lastNotice(); !strings.Contains(n.body, "day(s) of Drive upload") {
		t.Fatalf("drive notice must carry the upload estimate: %+v", n)
	}
	row, _, _ := e.led.ByToken(context.Background(), ledgerTokenFor(t, e, hash))
	if row.State != StateAdded || row.Destination != "drive:acct/library" || !row.BackendCalled {
		t.Fatalf("ledger %+v", row)
	}
}

func TestDriveOutcomes(t *testing.T) {
	cases := []struct {
		name   string
		p      publicationrequest.BatchProgress
		err    error
		where  string
		reason Reason
	}{
		{"existing", publicationrequest.BatchProgress{Total: 2, Done: 2, Existing: 2}, nil, "done-dup", ""},
		{"partial", publicationrequest.BatchProgress{Total: 2, Done: 2, Created: 1, Failed: 1, FirstError: publicationrequest.ErrSource}, nil, "done", ReasonDriveRefused},
		{"all refused", publicationrequest.BatchProgress{Total: 2, Done: 2, Failed: 2, FirstError: publicationrequest.ErrNotAllowed}, nil, "failed", ReasonDriveNotAllowed},
		{"all refused unknown", publicationrequest.BatchProgress{Total: 2, Done: 2, Failed: 2, FirstError: errBoom}, nil, "processing", ""},
		{"all empty", publicationrequest.BatchProgress{Total: 2, Done: 2, Skipped: 2}, nil, "failed", ReasonDriveNothing},
		{"private", publicationrequest.BatchProgress{}, fmt.Errorf("x: %w", publicationrequest.ErrPrivate), "failed", ReasonDrivePrivateRemote},
		{"unavailable", publicationrequest.BatchProgress{}, publicationrequest.ErrUnavailable, "failed", ReasonDriveUnavailable},
		{"cut short", publicationrequest.BatchProgress{Total: 2, Done: 1, Created: 1}, nil, "processing", ""},
		{"infra", publicationrequest.BatchProgress{}, errBoom, "processing", ""},
		{"cancelled", publicationrequest.BatchProgress{Total: 2, Done: 1}, context.Canceled, "processing", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t)
			e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
				return c.p, c.err
			}
			doc, _ := torrentDoc(t, "Pack", 2)
			e.drop("drive/a.torrent", doc)
			e.settle()
			switch c.where {
			case "done":
				if !e.exists(e.today()+"/a.torrent") || !strings.Contains(e.lastNotice().body, "1 file(s) refused") {
					t.Fatal("partial add is added, with the refused count")
				}
			case "done-dup":
				if !e.exists(e.today() + "/a.duplicate.torrent") {
					t.Fatal("only existing intents → duplicate")
				}
			case "failed":
				if !e.exists("_failed/a.torrent") || !strings.Contains(e.lastNotice().body, c.reason.Message()) {
					t.Fatalf("want failure %s", c.reason)
				}
			case "processing":
				if len(e.processing()) != 1 {
					t.Fatal("must stay in _processing")
				}
			}
		})
	}
}

// A crash after the backend created the intents but before the ledger
// recorded it: the retry finds them existing and still reports "added".
func TestDriveRecoveryAfterBackendCall(t *testing.T) {
	e := newEnv(t)
	calls := 0
	e.driveResult = func(publicationrequest.DirectBatchRequest) (publicationrequest.BatchProgress, error) {
		calls++
		if calls == 1 {
			return publicationrequest.BatchProgress{Total: 2, Done: 1, Created: 1}, context.DeadlineExceeded
		}
		return publicationrequest.BatchProgress{Total: 2, Done: 2, Existing: 1, Created: 0}, nil
	}
	doc, _ := torrentDoc(t, "Pack", 2)
	e.drop("drive/a.torrent", doc)
	e.settle()
	e.w.Scan(context.Background())
	if calls != 2 || !e.exists(e.today()+"/a.torrent") || e.lastNotice().title != "Watch folder: added" {
		t.Fatalf("calls %d; recovery must report added", calls)
	}
}

func TestDrivePrechecks(t *testing.T) {
	cases := map[string]struct {
		rel    string
		mutate func(*Config)
		reason Reason
	}{
		"unknown modifier": {"drive/_later/a.torrent", nil, ReasonModifierUnsupported},
		"disabled":         {"drive/a.torrent", func(c *Config) { c.Drive = nil }, ReasonDriveDisabled},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var muts []func(*Config)
			if c.mutate != nil {
				muts = append(muts, c.mutate)
			}
			e := newEnv(t, muts...)
			doc, _ := torrentDoc(t, "Pack", 2)
			e.drop(c.rel, doc)
			e.settle()
			if !e.exists("_failed/a.torrent") || len(e.drive) != 0 {
				t.Fatalf("want %s before any Drive call", c.reason)
			}
		})
	}
	w := &Worker{cfg: Config{Drive: func(context.Context, int64, publicationrequest.DirectBatchRequest, bool) (publicationrequest.BatchProgress, error) {
		return publicationrequest.BatchProgress{}, nil
	}}}
	a := Alias{Kind: "drive"}
	if r := w.precheck(a, Route{}, Item{DocSize: publicationpieces.MaxMetainfoBytes + 1}); r != ReasonDriveMetainfoLarge {
		t.Fatalf("large metainfo: %s", r)
	}
	if r := w.precheck(a, Route{}, Item{FileCount: publicationpieces.MaxFiles + 1}); r != ReasonDriveTooManyFiles {
		t.Fatalf("too many files: %s", r)
	}
}

func TestMessageAndHelpers(t *testing.T) {
	if humanBytes(500) != "500 B" || humanBytes(1536) != "1.5 KiB" || humanBytes(3<<40) != "3.0 TiB" {
		t.Fatal("humanBytes")
	}
	if uploadDays(1) != 1 || uploadDays(driveDailyBytes) != 1 || uploadDays(driveDailyBytes+1) != 2 {
		t.Fatal("uploadDays")
	}
	r, _ := parseRoute("homelab/a.torrent")
	if _, body := message(job{route: r}, outcome{state: StateAdded}); !strings.HasPrefix(body, "a.torrent → homelab") {
		t.Fatalf("fallback name: %q", body)
	}
	if got := safeFailedName(strings.Repeat("é", 150)+".torrent", "abcdef0123456789"); len(got) > 200 || !strings.HasSuffix(got, ".abcdef.torrent") {
		t.Fatalf("safe name %q", got)
	}
	if got := safeFailedName("x\x01y.verylongextensionxx", "abcdef0123456789"); strings.ContainsRune(got, '\x01') {
		t.Fatalf("safe name %q", got)
	}
}
