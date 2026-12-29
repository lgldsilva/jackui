package publicationrequest

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// torrentFixture builds a real two-file v1 .torrent and returns its bytes,
// infohash and file lengths.
func torrentFixture(t *testing.T) ([]byte, metainfo.Hash, []int64) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pack")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sizes := []int64{40_000, 70_000}
	for i, n := range sizes {
		if err := os.WriteFile(filepath.Join(dir, string(rune('a'+i))+".bin"), bytes.Repeat([]byte{byte(i + 1)}, int(n)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{PieceLength: 16 << 10}
	if err := info.BuildFromFilePath(dir); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mi.HashInfoBytes(), sizes
}

type fakeDownloads map[int]downloads.Download

func (f fakeDownloads) Get(_ context.Context, userID, id int) (*downloads.Download, error) {
	d, ok := f[id]
	if !ok || d.UserID != userID {
		return nil, sql.ErrNoRows
	}
	return &d, nil
}

type fakeMetainfo map[metainfo.Hash][]byte

func (f fakeMetainfo) Metainfo(_ context.Context, h metainfo.Hash) ([]byte, error) {
	if b, ok := f[h]; ok {
		return b, nil
	}
	return nil, os.ErrNotExist
}

type authz struct{ refuse error }

func (a authz) Authorize(context.Context, publicationintent.Authorization) error { return a.refuse }

type env struct {
	svc   *Service
	store *publicationintent.Store
	hash  metainfo.Hash
	sizes []int64
}

func newEnv(t *testing.T, refuse error) env {
	t.Helper()
	doc, hash, sizes := torrentFixture(t)
	store, err := publicationintent.NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	hex := hash.HexString()
	dls := fakeDownloads{
		1: {ID: 1, UserID: 5, InfoHash: hex, FileIndex: 1, FileSize: sizes[1], FilePath: "/bulk/alice/pack/b.bin", Status: downloads.StatusCompleted},
		2: {ID: 2, UserID: 5, InfoHash: hex, FileIndex: 0, FileSize: sizes[0], Status: "downloading"},
		3: {ID: 3, UserID: 5, InfoHash: hex, FileIndex: downloads.FileIndexWholeTorrent, Status: downloads.StatusCompleted},
		4: {ID: 4, UserID: 5, InfoHash: hex, FileIndex: 0, FileSize: 1, Status: downloads.StatusCompleted},
		5: {ID: 5, UserID: 5, InfoHash: "0123456789abcdef0123456789abcdef01234567", FileIndex: 0, FileSize: 3, Status: downloads.StatusCompleted},
	}
	svc, err := New(Config{NodeID: "node-pub", Downloads: dls, Metainfo: fakeMetainfo{hash: doc}, Authorizer: authz{refuse: refuse}, Intents: store})
	if err != nil {
		t.Fatal(err)
	}
	return env{svc: svc, store: store, hash: hash, sizes: sizes}
}

// A completed file of the user's own download becomes a staged
// torrent_v1_pieces intent whose origin is the file's exact geometry in the
// cached .torrent; asking again returns the same intent.
func TestPublishDownloadCreatesAPiecesIntentOnce(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	in, err := e.svc.PublishDownload(ctx, 5, 1, "acct@example.com", "library")
	if err != nil {
		t.Fatal(err)
	}
	want := publicationintent.OriginIdentity{InfoHash: e.hash.HexString(), FileIndex: 1, Offset: e.sizes[0], Length: e.sizes[1]}
	if in.State != publicationintent.Staged || in.EvidenceMode != publicationintent.EvidenceTorrentV1Pieces || in.OwnerID != 5 ||
		in.SourceNodeID != "node-pub" || in.TargetAccountID != "acct@example.com" || in.DestinationID != "library" ||
		in.ContentSize != e.sizes[1] || in.DigestAlgorithm != "sha256" || in.Origin == nil || *in.Origin != want {
		t.Fatalf("intent=%+v origin=%+v, want a staged pieces intent at %+v", in, in.Origin, want)
	}
	again, err := e.svc.PublishDownload(ctx, 5, 1, "acct@example.com", "library")
	if err != nil || again.ID != in.ID {
		t.Fatalf("second request: id=%s err=%v, want the same intent %s", again.ID, err, in.ID)
	}
	if list, _ := e.store.ForOwner(ctx, 5, 10, nil); len(list) != 1 {
		t.Fatalf("intents=%d, want one", len(list))
	}
	other, err := e.svc.PublishDownload(ctx, 5, 1, "acct@example.com", "archive")
	if err != nil || other.ID == in.ID {
		t.Fatalf("another destination: id=%s err=%v, want a distinct intent", other.ID, err)
	}
}

func TestPublishDownloadRefusals(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		user int64
		id   int
		want error
	}{
		"another user's download": {6, 1, ErrNotFound},
		"unknown download":        {5, 99, ErrNotFound},
		"not completed":           {5, 2, ErrNotReady},
		"whole-torrent row":       {5, 3, ErrNotReady},
		"size disagrees":          {5, 4, ErrSource},
		"no cached .torrent":      {5, 5, ErrSource},
	} {
		if _, err := e.svc.PublishDownload(ctx, tc.user, tc.id, "acct", "library"); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err=%v, want %v", name, err, tc.want)
		}
	}
	for name, args := range map[string][2]string{"no account": {"", "library"}, "no destination": {"acct", " "}} {
		if _, err := e.svc.PublishDownload(ctx, 5, 1, args[0], args[1]); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
	if _, err := e.svc.PublishDownload(ctx, 0, 1, "acct", "library"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("anonymous user: err=%v, want ErrInvalid", err)
	}
	if list, _ := e.store.ForOwner(ctx, 5, 10, nil); len(list) != 0 {
		t.Fatalf("a refusal created %d intents", len(list))
	}
}

// Without a grant nothing is created.
func TestPublishDownloadRequiresTheGrant(t *testing.T) {
	refusal := errors.New("not granted")
	e := newEnv(t, refusal)
	_, err := e.svc.PublishDownload(context.Background(), 5, 1, "acct", "library")
	if !errors.Is(err, ErrNotAllowed) || !errors.Is(err, refusal) {
		t.Fatalf("err=%v, want ErrNotAllowed carrying the authorizer's refusal", err)
	}
	if list, _ := e.store.ForOwner(context.Background(), 5, 10, nil); len(list) != 0 {
		t.Fatalf("created %d intents without a grant", len(list))
	}
}

func TestNewRefusesAnIncompleteConfig(t *testing.T) {
	for name, cfg := range map[string]Config{
		"empty":    {},
		"bad node": {NodeID: "Node X", Downloads: fakeDownloads{}, Metainfo: fakeMetainfo{}, Authorizer: authz{}, Intents: &publicationintent.Store{}},
	} {
		if _, err := New(cfg); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: err=%v, want ErrInvalid", name, err)
		}
	}
}

// singleFileTorrent builds a v1 .torrent holding one file (no files list).
func singleFileTorrent(t *testing.T, size int) ([]byte, metainfo.Hash) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "movie.mkv")
	if err := os.WriteFile(path, bytes.Repeat([]byte{7}, size), 0o600); err != nil {
		t.Fatal(err)
	}
	info := metainfo.Info{PieceLength: 16 << 10}
	if err := info.BuildFromFilePath(path); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: infoBytes}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mi.HashInfoBytes()
}

// The UI stores a one-file torrent picked whole as a whole-torrent row; it
// publishes as file 0, the same intent a file-0 row would create.
func TestPublishDownloadAcceptsAWholeRowOfASingleFileTorrent(t *testing.T) {
	doc, hash := singleFileTorrent(t, 50_000)
	store, err := publicationintent.NewPostgresStore(dbtest.NewIsolatedDB(t))
	if err != nil {
		t.Fatal(err)
	}
	dls := fakeDownloads{
		7: {ID: 7, UserID: 5, InfoHash: hash.HexString(), FileIndex: downloads.FileIndexWholeTorrent, FileSize: 50_000, Status: downloads.StatusCompleted},
		8: {ID: 8, UserID: 5, InfoHash: hash.HexString(), FileIndex: 0, FileSize: 50_000, Status: downloads.StatusCompleted},
	}
	svc, err := New(Config{NodeID: "node-pub", Downloads: dls, Metainfo: fakeMetainfo{hash: doc}, Authorizer: authz{}, Intents: store})
	if err != nil {
		t.Fatal(err)
	}
	whole, err := svc.PublishDownload(context.Background(), 5, 7, "acct", "library")
	if err != nil {
		t.Fatal(err)
	}
	if whole.Origin == nil || whole.Origin.FileIndex != 0 || whole.Origin.Length != 50_000 || whole.ContentSize != 50_000 {
		t.Fatalf("intent=%+v origin=%+v, want file 0 of 50000 bytes", whole, whole.Origin)
	}
	file0, err := svc.PublishDownload(context.Background(), 5, 8, "acct", "library")
	if err != nil || file0.ID != whole.ID {
		t.Fatalf("file-0 row: id=%s err=%v, want the same intent %s", file0.ID, err, whole.ID)
	}
}

// The journal keeps one intent per (owner, logical destination, asset):
// the same file to the same logical name in another account is a clear
// conflict, never an internal error.
func TestPublishDownloadReportsTheSameDestinationNameInAnotherAccount(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	if _, err := e.svc.PublishDownload(ctx, 5, 1, "acct-a", "movies"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.PublishDownload(ctx, 5, 1, "acct-b", "movies"); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("err=%v, want ErrDuplicate", err)
	}
}

type conflictIntents struct{ getErr error }

func (conflictIntents) Create(context.Context, publicationintent.Intent) (publicationintent.Intent, error) {
	return publicationintent.Intent{}, publicationintent.ErrConflict
}
func (c conflictIntents) Get(context.Context, string) (publicationintent.Intent, error) {
	return publicationintent.Intent{}, c.getErr
}
func (conflictIntents) Restage(context.Context, int64, string) (publicationintent.Intent, error) {
	return publicationintent.Intent{}, publicationintent.ErrConflict
}
func (conflictIntents) RestageOn(context.Context, int64, string, publicationintent.Placement) (publicationintent.Intent, error) {
	return publicationintent.Intent{}, publicationintent.ErrConflict
}

// A failed lookup after a conflict is that failure, not a duplicate.
func TestPublishDownloadKeepsALookupFailure(t *testing.T) {
	doc, hash, sizes := torrentFixture(t)
	dls := fakeDownloads{1: {ID: 1, UserID: 5, InfoHash: hash.HexString(), FileIndex: 1, FileSize: sizes[1], Status: downloads.StatusCompleted}}
	blip := errors.New("db blip")
	svc, err := New(Config{NodeID: "node-pub", Downloads: dls, Metainfo: fakeMetainfo{hash: doc}, Authorizer: authz{}, Intents: conflictIntents{getErr: blip}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PublishDownload(context.Background(), 5, 1, "acct", "library"); !errors.Is(err, blip) || errors.Is(err, ErrDuplicate) {
		t.Fatalf("err=%v, want the lookup failure", err)
	}
}

// A completed download is a file on this node's disks: the folder it sits in
// may withhold publication from the account, whatever the grant says.
func TestPublishDownloadAsksAboutTheSourceFile(t *testing.T) {
	for name, tc := range map[string]struct {
		allowed bool
		err     error
		want    error
	}{
		"refused": {false, nil, ErrNotAllowed},
		"unknown": {false, errors.New("mount away"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil)
			e.svc.cfg.SourceAllowed = func(_ context.Context, userID int64, path string) (bool, error) {
				if userID != 5 || path != "/bulk/alice/pack/b.bin" {
					t.Errorf("asked about user %d, %q; want the download's owner and file", userID, path)
				}
				return tc.allowed, tc.err
			}
			_, err := e.svc.PublishDownload(context.Background(), 5, 1, "acct", "library")
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) || (tc.err != nil && (!errors.Is(err, tc.err) || errors.Is(err, ErrNotAllowed))) {
				t.Fatalf("err = %v", err)
			}
			if list, _ := e.store.ForOwner(context.Background(), 5, 10, nil); len(list) != 0 {
				t.Fatalf("created %d intents for a source that was not allowed", len(list))
			}
		})
	}
	e := newEnv(t, nil)
	e.svc.cfg.SourceAllowed = func(context.Context, int64, string) (bool, error) { return true, nil }
	if _, err := e.svc.PublishDownload(context.Background(), 5, 1, "acct", "library"); err != nil {
		t.Fatalf("an allowed source: %v", err)
	}
}
