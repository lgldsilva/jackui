package publicationintent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

const packHash = "abcdefabcdefabcdefabcdefabcdefabcdefabcd"

// packIntent is file idx of a swarm pack for owner, published to (acct, dest).
func packIntent(owner int64, hash string, idx int, acct, dest string) Intent {
	in := stagedFixture()
	in.OwnerID = owner
	in.ID = fmt.Sprintf("pack-%d-%s-%d-%s-%s", owner, hash[:6], idx, acct, dest)
	in.IdempotencyKey = "key-" + in.ID
	in.SourceNodeID = "node-pack"
	in.SourcePath = fmt.Sprintf("swarm/%s/%d", hash, idx)
	in.AssetID = fmt.Sprintf("torrent:%s:%d", hash, idx)
	in.AssetVersion = hash
	in.DestinationID, in.TargetAccountID = dest, acct
	in.EvidenceMode = EvidenceTorrentV1Pieces
	in.Origin = &OriginIdentity{InfoHash: hash, FileIndex: idx, Offset: int64(idx) * in.ContentSize, Length: in.ContentSize}
	in.DisplayName = fmt.Sprintf("f%04d.bin", idx)
	in.RemoteDir = "Big Pack [" + hash[:8] + "]/d" + fmt.Sprint(idx%3)
	return in
}

func newPackStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// CreateMany commits exactly what Create commits (row + origin); an existing
// id is left out of the result (a conflict), and nothing else changes.
func TestCreateManyMatchesCreate(t *testing.T) {
	store := newPackStore(t)
	ctx := context.Background()
	one, err := store.Create(ctx, packIntent(5, packHash, 0, "a", "l"))
	if err != nil {
		t.Fatal(err)
	}
	batch := []Intent{packIntent(5, packHash, 0, "a", "l"), packIntent(5, packHash, 1, "a", "l"), packIntent(5, packHash, 2, "a", "l")}
	batch[2].TargetNodeID = batch[2].SourceNodeID
	created, err := store.CreateMany(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 2 || created[batch[0].ID].ID != "" {
		t.Fatalf("created %d (%v), want files 1 and 2 only", len(created), created)
	}
	for _, in := range batch[1:] {
		got, err := store.Get(ctx, in.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != Staged || got.Origin == nil || *got.Origin != *in.Origin || got.RemoteDir != in.RemoteDir ||
			got.DisplayName != in.DisplayName || got.TargetNodeID != in.TargetNodeID || got.EvidenceMode != EvidenceTorrentV1Pieces ||
			got.ContentDigest != one.ContentDigest || got.Revision != one.Revision {
			t.Fatalf("stored %+v origin %+v, want what Create stores for %+v", got, got.Origin, in)
		}
		if r := created[in.ID]; r.Origin == nil || *r.Origin != *in.Origin || r.State != Staged {
			t.Fatalf("returned %+v", r)
		}
	}
}

// Any refusal creates nothing at all, so the caller can fall back to Create
// per intent and learn which one refused.
func TestCreateManyIsAllOrNothing(t *testing.T) {
	store := newPackStore(t)
	ctx := context.Background()
	// Another origin already bound to file 1's source tuple (0021).
	other := packIntent(6, packHash, 1, "x", "y")
	other.Origin.Offset++
	if _, err := store.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	batch := []Intent{packIntent(5, packHash, 0, "a", "l"), packIntent(5, packHash, 1, "a", "l")}
	if _, err := store.CreateMany(ctx, batch); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("bound source: err=%v, want ErrSourceMismatch", err)
	}
	if _, err := store.Get(ctx, batch[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("file 0 survived a refused batch: %v", err)
	}
	manifest := packIntent(5, packHash, 3, "a", "l")
	manifest.EvidenceMode = ""
	tooMany := make([]Intent, MaxCreateMany+1)
	for name, ins := range map[string][]Intent{
		"empty":         nil,
		"too many":      tooMany,
		"duplicate id":  {packIntent(5, packHash, 4, "a", "l"), packIntent(5, packHash, 4, "a", "l")},
		"manifest mode": {manifest},
		"invalid":       {{ID: "x"}},
	} {
		if _, err := store.CreateMany(ctx, ins); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
	if _, err := (*Store)(nil).CreateMany(ctx, batch); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil store: %v", err)
	}
}

// packFixture: owner 5 has a 6-file pack (one running, one failed, two
// cancelled, one archived), a standalone intent, and another pack to another
// destination; owner 9 has the same torrent too.
func packFixture(t *testing.T) (*Store, PackKey, []Intent) {
	t.Helper()
	store := newPackStore(t)
	ctx := context.Background()
	var ins []Intent
	for i := 0; i < 6; i++ {
		in, err := store.Create(ctx, packIntent(5, packHash, i, "a", "l"))
		if err != nil {
			t.Fatal(err)
		}
		ins = append(ins, in)
	}
	for _, in := range []Intent{packIntent(5, packHash, 0, "a", "other"), packIntent(9, packHash, 0, "a", "l")} {
		if _, err := store.Create(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	single := packIntent(5, packHash, 7, "a", "l")
	single.ID, single.IdempotencyKey, single.RemoteDir = "standalone", "standalone-key", ""
	single.SourcePath = "swarm/" + packHash + "/7"
	if _, err := store.Create(ctx, single); err != nil {
		t.Fatal(err)
	}
	node := nodeLeaseForIntent(t, store.db, ins[0].ID)
	running, err := store.Claim(ctx, ins[0].ID, node, "w", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ins[0] = running
	failed, err := store.Claim(ctx, ins[1].ID, node, "w", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fail(ctx, leaseFor(t, failed), "boom"); err != nil {
		t.Fatal(err)
	}
	for _, i := range []int{2, 3} {
		if _, err := store.Cancel(ctx, 5, ins[i].ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Archive(ctx, 5, ins[4].ID); err != nil {
		t.Fatal(err)
	}
	return store, PackKey{InfoHash: packHash, AccountID: "a", LogicalID: "l"}, ins
}

func TestPacksAggregateAnOwnersPacks(t *testing.T) {
	store, key, ins := packFixture(t)
	ctx := context.Background()
	packs, err := store.Packs(ctx, 5, MaxPacks, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(packs) != 2 {
		t.Fatalf("packs %+v, want the two destinations of owner 5 (the standalone intent is no pack)", packs)
	}
	var p PackSummary
	for _, c := range packs {
		if c.PackKey == key {
			p = c
		}
	}
	size := ins[0].ContentSize
	if p.Total != 6 || p.Running != 1 || p.Waiting != 2 || p.Failed != 1 || p.Cancelled != 2 || p.Verified != 0 || p.Archived != 1 ||
		p.TotalBytes != 6*size || p.VerifiedBytes != 0 || p.Folder != "Big Pack [abcdefab]" ||
		len(p.Nodes) != 1 || p.Nodes[0] != "node-pack" || len(p.RunningIDs) != 1 || p.RunningIDs[0] != ins[0].ID {
		t.Fatalf("summary %+v", p)
	}
	if p.CreatedAt.IsZero() || p.UpdatedAt.Before(p.CreatedAt) {
		t.Fatalf("times %v %v", p.CreatedAt, p.UpdatedAt)
	}
	if others, err := store.Packs(ctx, 9, 10, nil); err != nil || len(others) != 1 || others[0].Total != 1 {
		t.Fatalf("owner 9: %+v err=%v", others, err)
	}
	for name, call := range map[string]func() error{
		"owner 0":    func() error { _, err := store.Packs(ctx, 0, 1, nil); return err },
		"limit 0":    func() error { _, err := store.Packs(ctx, 5, 0, nil); return err },
		"over limit": func() error { _, err := store.Packs(ctx, 5, MaxPacks+1, nil); return err },
	} {
		if err := call(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestPackPageOrdersFiltersAndPages(t *testing.T) {
	store, key, ins := packFixture(t)
	ctx := context.Background()
	page, err := store.PackPage(ctx, 5, key, PackAll, 0, MaxPackPage, nil)
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, in := range page {
		order = append(order, in.ID)
	}
	if len(page) != 6 || page[0].ID != ins[0].ID || page[1].ID != ins[1].ID || page[2].State != Staged || page[3].State != Staged ||
		page[4].Failure != CancelledFailure || page[5].Failure != CancelledFailure {
		t.Fatalf("order %v, want running, refused, queued, cancelled", order)
	}
	archived := 0
	for _, in := range page {
		if in.ArchivedAt != nil {
			archived++
		}
	}
	if archived != 1 {
		t.Fatalf("archived marks %d, want 1", archived)
	}
	for f, want := range map[PackFilter]int{PackActive: 3, PackFailed: 3, PackDone: 0} {
		got, err := store.PackPage(ctx, 5, key, f, 0, 10, nil)
		if err != nil || len(got) != want {
			t.Fatalf("filter %s: %d err=%v, want %d", f, len(got), err, want)
		}
	}
	second, err := store.PackPage(ctx, 5, key, PackAll, 4, 10, nil)
	if err != nil || len(second) != 2 || second[0].ID != page[4].ID {
		t.Fatalf("offset 4: %d err=%v", len(second), err)
	}
	if got, err := store.PackPage(ctx, 9, key, PackAll, 0, 10, nil); err != nil || len(got) != 1 {
		t.Fatalf("owner 9 sees %d err=%v, want only their own file", len(got), err)
	}
	bad := key
	bad.InfoHash = "zz"
	for name, call := range map[string]func() error{
		"bad hash":   func() error { _, err := store.PackPage(ctx, 5, bad, PackAll, 0, 1, nil); return err },
		"bad filter": func() error { _, err := store.PackPage(ctx, 5, key, "x", 0, 1, nil); return err },
		"neg offset": func() error { _, err := store.PackPage(ctx, 5, key, PackAll, -1, 1, nil); return err },
		"over limit": func() error { _, err := store.PackPage(ctx, 5, key, PackAll, 0, MaxPackPage+1, nil); return err },
		"no account": func() error {
			_, err := store.PackPage(ctx, 5, PackKey{InfoHash: packHash, LogicalID: "l"}, PackAll, 0, 1, nil)
			return err
		},
		"members bad":  func() error { _, err := store.PackMembers(ctx, 5, bad); return err },
		"cancel bad":   func() error { _, err := store.CancelPack(ctx, 0, key); return err },
		"standalone 0": func() error { _, err := store.ForOwnerStandalone(ctx, 5, 0, nil); return err },
	} {
		if err := call(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Cancel and resume act on the whole pack of the owner and nothing else.
func TestCancelAndRestagePack(t *testing.T) {
	store, key, ins := packFixture(t)
	ctx := context.Background()
	n, err := store.CancelPack(ctx, 5, key)
	if err != nil || n != 3 {
		t.Fatalf("cancelled %d err=%v, want the running + 2 queued files", n, err)
	}
	if got, _ := store.Get(ctx, ins[0].ID); got.State != Failed || got.Failure != CancelledFailure || got.Lease != nil {
		t.Fatalf("running file after cancel: %+v", got)
	}
	n, err = store.RestagePack(ctx, 5, key)
	if err != nil || n != 5 {
		t.Fatalf("restaged %d err=%v, want the 5 cancelled files (never the refused one)", n, err)
	}
	if got, _ := store.Get(ctx, ins[1].ID); got.State != Failed || got.Failure != "boom" {
		t.Fatalf("refused file was restaged: %+v", got)
	}
	members, err := store.PackMembers(ctx, 5, key)
	if err != nil || len(members) != 6 || members[0].RemoteDir == "" {
		t.Fatalf("members %d err=%v", len(members), err)
	}
	other, err := store.PackMembers(ctx, 5, PackKey{InfoHash: packHash, AccountID: "a", LogicalID: "other"})
	if err != nil || len(other) != 1 || other[0].State != Staged {
		t.Fatalf("other destination touched: %+v err=%v", other, err)
	}
	if n, err := store.CancelPack(ctx, 9, PackKey{InfoHash: strings.ToUpper(packHash), AccountID: "a", LogicalID: "l"}); err != nil || n != 1 {
		t.Fatalf("owner 9 cancel: %d err=%v", n, err)
	}
}

func TestForOwnerStandaloneLeavesPacksOut(t *testing.T) {
	store, _, _ := packFixture(t)
	got, err := store.ForOwnerStandalone(context.Background(), 5, MaxOwnerList, nil)
	if err != nil || len(got) != 1 || got[0].ID != "standalone" {
		t.Fatalf("standalone list %+v err=%v", got, err)
	}
}

// A pack tells why it does not seed: the most common reason, leaving out the
// files that have nothing to seed and the archived ones.
func TestPacksTellWhyTheyDoNotSeed(t *testing.T) {
	store, key, ins := packFixture(t)
	ctx := context.Background()
	summary := func() PackSummary {
		t.Helper()
		packs, err := store.Packs(ctx, 5, MaxPacks, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range packs {
			if p.PackKey == key {
				return p
			}
		}
		t.Fatal("pack gone")
		return PackSummary{}
	}
	if p := summary(); p.SeedErrors != 0 || p.SeedReason != "" {
		t.Fatalf("no request: %d %q", p.SeedErrors, p.SeedReason)
	}
	live := []string{}
	for _, in := range ins {
		var archived bool
		if err := store.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM publication_intent_archives WHERE intent_id=$1)`, in.ID).Scan(&archived); err != nil {
			t.Fatal(err)
		}
		reason := "archived reason"
		if !archived {
			live = append(live, in.ID)
			reason = []string{SeedErrorEmptyFile, SeedErrorEmptyFile, SeedErrorEmptyFile, "mount missing", "mount missing"}[len(live)-1]
		}
		if _, err := store.db.Exec(`UPDATE publication_intents SET seed_requested=true, seed_error=$2 WHERE id=$1`, in.ID, reason); err != nil {
			t.Fatal(err)
		}
	}
	if p := summary(); p.SeedErrors != 2 || p.SeedReason != "mount missing" {
		t.Fatalf("errors %d reason %q, want 2 and the mount", p.SeedErrors, p.SeedReason)
	}
}
