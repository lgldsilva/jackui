package publicationrequest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// newFolderService publishes for real into a database with a common and a
// private destination; folder answers what the registry would.
func newFolderService(t *testing.T, doc []byte, hash metainfo.Hash, dls fakeDownloads, folder func(int64) string) *Service {
	t.Helper()
	db := dbtest.NewIsolatedDB(t)
	for _, q := range []string{
		`INSERT INTO users (id, username, password_hash) VALUES (5, 'Rafaella', 'x'), (6, 'ana', 'x')`,
		`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, per_user)
		 VALUES ('acct', 'library', 'f1', '/mnt/lib', false), ('acct', 'privado', 'f2', '/mnt/privado', true)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	store, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := New(Config{NodeID: "node-pub", Downloads: dls, Metainfo: fakeMetainfo{hash: doc}, Authorizer: authz{}, Intents: store,
		Resolver: &fakeResolver{cache: fakeMetainfo{hash: doc}, docs: map[metainfo.Hash][]byte{hash: doc}},
		UserFolder: func(_ context.Context, user int64, _, logical string) (string, error) {
			if logical != "privado" {
				return "", nil
			}
			return folder(user), nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func names(user int64) string { return map[int64]string{5: "Rafaella", 6: "ana"}[user] }

func TestPublicationsGoIntoTheOwnersFolder(t *testing.T) {
	doc, hash, sizes := torrentFixture(t)
	ctx := context.Background()
	dls := fakeDownloads{1: {ID: 1, UserID: 5, InfoHash: hash.HexString(), FileIndex: 1, FileSize: sizes[1], FilePath: "/bulk/b.bin", Status: downloads.StatusCompleted}}
	svc := newFolderService(t, doc, hash, dls, names)

	in, err := svc.PublishDownload(ctx, 5, 1, "acct", "privado")
	if err != nil || in.RemoteDir != "Rafaella" {
		t.Fatalf("completed download: dir = %q (%v), want Rafaella", in.RemoteDir, err)
	}
	if in, err = svc.PublishDownload(ctx, 5, 1, "acct", "library"); err != nil || in.RemoteDir != "" {
		t.Fatalf("common destination: dir = %q (%v), want none", in.RemoteDir, err)
	}

	r := DirectRequest{Magnet: "magnet:?xt=urn:btih:" + hash.HexString(), FileIndex: 0, Account: "acct", Logical: "library"}
	common, err := svc.PublishDirect(ctx, 5, r)
	if err != nil || strings.HasPrefix(common.RemoteDir, "Rafaella") {
		t.Fatalf("common destination: %q (%v)", common.RemoteDir, err)
	}
	r.Logical = "privado"
	seen := map[string]bool{}
	for _, user := range []int64{5, 6} {
		in, err := svc.PublishDirect(ctx, user, r)
		if err != nil {
			t.Fatal(err)
		}
		if want := under(names(user), common.RemoteDir); in.RemoteDir != want || in.OwnerID != user {
			t.Errorf("user %d: dir = %q, want %q", user, in.RemoteDir, want)
		}
		seen[in.ID] = true
		again, err := svc.PublishDirect(ctx, user, r)
		if err != nil || again.ID != in.ID {
			t.Errorf("asking again: %q (%v), want the same intent", again.ID, err)
		}
	}
	if len(seen) != 2 {
		t.Error("the same torrent sent by two users must be two publications")
	}
}

func TestBatchGoesIntoTheOwnersFolder(t *testing.T) {
	doc, hash, _ := syntheticPack(t, 120)
	svc := newFolderService(t, doc, hash, fakeDownloads{}, names)
	r := DirectBatchRequest{Magnet: "magnet:?xt=urn:btih:" + hash.HexString(), All: true, Account: "acct", Logical: "privado"}
	for _, subdir := range []string{"", "Films/2026"} {
		r.Subdir = subdir
		user := int64(5)
		if subdir != "" {
			user = 6
		}
		p, _, got := runBatch(t, svc, user, r)
		if p.Created != 120 || len(got) != 120 {
			t.Fatalf("subdir %q: %+v", subdir, p)
		}
		prefix := under(names(user), subdir) + "/Big Pack ["
		for _, in := range got {
			if !strings.HasPrefix(in.RemoteDir, prefix) {
				t.Fatalf("subdir %q: dir = %q, want prefix %q", subdir, in.RemoteDir, prefix)
			}
		}
	}
}

func TestUnusableFolderNamesAreRefused(t *testing.T) {
	doc, hash, sizes := torrentFixture(t)
	ctx := context.Background()
	dls := fakeDownloads{1: {ID: 1, UserID: 5, InfoHash: hash.HexString(), FileIndex: 1, FileSize: sizes[1], FilePath: "/bulk/b.bin", Status: downloads.StatusCompleted}}
	magnet := "magnet:?xt=urn:btih:" + hash.HexString()
	// "someone" is a fine name, but not this user's: the database refuses it.
	for _, name := range []string{"a/b", ".", "..", `a\b`, "a\x00b", " padded ", strings.Repeat("x", 400), "someone"} {
		t.Run(fmt.Sprintf("%.12q", name), func(t *testing.T) {
			svc := newFolderService(t, doc, hash, dls, func(int64) string { return name })
			_, download := svc.PublishDownload(ctx, 5, 1, "acct", "privado")
			_, direct := svc.PublishDirect(ctx, 5, DirectRequest{Magnet: magnet, Account: "acct", Logical: "privado"})
			for what, err := range map[string]error{"download": download, "direct": direct} {
				if !errors.Is(err, ErrUserFolder) {
					t.Errorf("%s: %v, want ErrUserFolder", what, err)
				}
			}
			b, err := svc.PrepareDirectBatch(ctx, 5, DirectBatchRequest{Magnet: magnet, All: true, Account: "acct", Logical: "privado"})
			if name != "someone" && !errors.Is(err, ErrUserFolder) {
				t.Errorf("batch: %v, want ErrUserFolder", err)
			}
			if err == nil {
				if p, _ := b.Run(ctx, nil, nil); p.Created != 0 {
					t.Errorf("batch created %d publications", p.Created)
				}
			}
		})
	}
}

func TestUserFolderLookupFailureStopsThePublication(t *testing.T) {
	doc, hash, _ := torrentFixture(t)
	svc := newFolderService(t, doc, hash, fakeDownloads{}, names)
	outage := errors.New("database away")
	svc.cfg.UserFolder = func(context.Context, int64, string, string) (string, error) { return "", outage }
	if _, err := svc.PublishDirect(context.Background(), 5, DirectRequest{Magnet: "magnet:?xt=urn:btih:" + hash.HexString(), Account: "acct", Logical: "library"}); !errors.Is(err, outage) {
		t.Errorf("err = %v: an unknown folder must never read as the destination itself", err)
	}
}

// The user's folder counts towards the depth Drive accepts.
func TestDeepTorrentStillFitsUnderTheUserFolder(t *testing.T) {
	path := make([]string, maxRemoteDirDepth) // with the pack's own folder: exactly the limit
	for i := range path {
		path[i] = fmt.Sprintf("d%d", i)
	}
	info := metainfo.Info{Name: "Deep", PieceLength: 1 << 14, Pieces: make([]byte, 20), Files: []metainfo.FileInfo{{Path: path, Length: 4}}}
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: raw}
	var doc bytes.Buffer
	if err := mi.Write(&doc); err != nil {
		t.Fatal(err)
	}
	hash := mi.HashInfoBytes()
	svc := newFolderService(t, doc.Bytes(), hash, fakeDownloads{}, names)
	for logical, prefix := range map[string]string{"library": "Deep [", "privado": "Rafaella/Deep ["} {
		in, err := svc.PublishDirect(t.Context(), 5, DirectRequest{Magnet: "magnet:?xt=urn:btih:" + hash.HexString(), Account: "acct", Logical: logical})
		if err != nil || !strings.HasPrefix(in.RemoteDir, prefix) || strings.Count(in.RemoteDir, "/") >= maxRemoteDirDepth {
			t.Errorf("%s: %q (%v)", logical, in.RemoteDir, err)
		}
	}
}
