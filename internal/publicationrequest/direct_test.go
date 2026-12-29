package publicationrequest

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// fakeResolver stands in for the streamer: resolving a magnet "fetches" the
// metainfo into the node's cache (the fakeMetainfo map).
type fakeResolver struct {
	cache fakeMetainfo
	docs  map[metainfo.Hash][]byte
	calls int
	err   error
	seen  *[]string
}

func (r *fakeResolver) ResolveMetainfo(_ context.Context, magnet string) (metainfo.Hash, error) {
	r.calls++
	if r.seen != nil {
		*r.seen = append(*r.seen, magnet)
	}
	if r.err != nil {
		return metainfo.Hash{}, r.err
	}
	m, err := metainfo.ParseMagnetUri(magnet)
	if err != nil {
		return metainfo.Hash{}, err
	}
	doc, ok := r.docs[m.InfoHash]
	if !ok {
		return metainfo.Hash{}, errors.New("no peers")
	}
	r.cache[m.InfoHash] = doc
	return m.InfoHash, nil
}

type directEnv struct {
	env
	resolver *fakeResolver
	cache    fakeMetainfo
}

// newDirectEnv starts with an EMPTY metainfo cache: the torrent is only
// known to the resolver, as for a torrent never downloaded on this node.
func newDirectEnv(t *testing.T, refusePrivate bool, extra ...[]byte) directEnv {
	t.Helper()
	doc, hash, sizes := torrentFixture(t)
	db := dbtest.NewIsolatedDB(t)
	// Tracker associations reference the publishing account, like a real request.
	dbtest.SeedUsers(t, db, 5)
	store, err := publicationintent.NewPostgresStore(db)
	if err != nil {
		t.Fatal(err)
	}
	cache := fakeMetainfo{}
	res := &fakeResolver{cache: cache, docs: map[metainfo.Hash][]byte{hash: doc}}
	for _, d := range extra {
		mi, err := metainfo.Load(bytes.NewReader(d))
		if err != nil {
			t.Fatal(err)
		}
		res.docs[mi.HashInfoBytes()] = d
	}
	svc, err := New(Config{NodeID: "node-pub", Downloads: fakeDownloads{}, Metainfo: cache, Authorizer: authz{}, Intents: store,
		Resolver: res, RefusePrivate: refusePrivate})
	if err != nil {
		t.Fatal(err)
	}
	return directEnv{env: env{svc: svc, store: store, hash: hash, sizes: sizes}, resolver: res, cache: cache}
}

func privateTorrent(t *testing.T) []byte {
	t.Helper()
	yes := true
	info := metainfo.Info{PieceLength: 16 << 10, Name: "secret.bin", Length: 20_000, Private: &yes, Pieces: make([]byte, 40)}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: infoBytes}).Write(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A file of a torrent this node never downloaded becomes a swarm intent:
// the metainfo is fetched once (then cached), the geometry and the name come
// from it, and asking again returns the same intent.
func TestPublishDirectCreatesASwarmIntentOnce(t *testing.T) {
	e := newDirectEnv(t, false)
	ctx := context.Background()
	req := DirectRequest{InfoHash: e.hash.HexString(), FileIndex: 1, Account: "acct@example.com", Logical: "library"}
	in, err := e.svc.PublishDirect(ctx, 5, req)
	if err != nil {
		t.Fatal(err)
	}
	h := e.hash.HexString()
	want := publicationintent.OriginIdentity{InfoHash: h, FileIndex: 1, Offset: e.sizes[0], Length: e.sizes[1]}
	if in.SourcePath != "swarm/"+h+"/1" || in.DisplayName != "b.bin" || in.ContentSize != e.sizes[1] ||
		in.State != publicationintent.Staged || in.Origin == nil || *in.Origin != want || in.SourceNodeID != "node-pub" {
		t.Fatalf("intent=%+v origin=%+v, want a staged swarm intent named b.bin at %+v", in, in.Origin, want)
	}
	// A pack file publishes into the torrent's folder (#356).
	if !strings.HasSuffix(in.RemoteDir, " ["+h[:8]+"]") || !publicationintent.ValidRemoteDir(in.RemoteDir) || strings.Contains(in.RemoteDir, "/") {
		t.Fatalf("RemoteDir=%q, want the torrent's top folder", in.RemoteDir)
	}
	if !IsSwarmSource(in.SourcePath) {
		t.Fatalf("IsSwarmSource(%q)=false", in.SourcePath)
	}
	again, err := e.svc.PublishDirect(ctx, 5, DirectRequest{Magnet: "magnet:?xt=urn:btih:" + h + "&dn=pack", FileIndex: 1, Account: "acct@example.com", Logical: "library"})
	if err != nil || again.ID != in.ID {
		t.Fatalf("second request: id=%s err=%v, want %s", again.ID, err, in.ID)
	}
	if e.resolver.calls != 1 {
		t.Fatalf("resolver calls=%d, want 1 (the second request reads the cached metainfo)", e.resolver.calls)
	}
}

// A file already published from a completed download is the same
// publication: the direct request returns that intent, not a second one.
func TestPublishDirectReturnsTheLocalPublicationOfTheSameFile(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	local, err := e.svc.PublishDownload(ctx, 5, 1, "acct@example.com", "library")
	if err != nil {
		t.Fatal(err)
	}
	if local.DisplayName != "b.bin" || IsSwarmSource(local.SourcePath) {
		t.Fatalf("local intent name=%q path=%q, want b.bin from the node's copy", local.DisplayName, local.SourcePath)
	}
	e.svc.cfg.Resolver = &fakeResolver{}
	direct, err := e.svc.PublishDirect(ctx, 5, DirectRequest{InfoHash: e.hash.HexString(), FileIndex: 1, Account: "acct@example.com", Logical: "library"})
	if err != nil || direct.ID != local.ID {
		t.Fatalf("direct id=%s err=%v, want the local publication %s", direct.ID, err, local.ID)
	}
}

func TestPublishDirectRefusals(t *testing.T) {
	ctx := context.Background()
	priv := privateTorrent(t)
	privMI, _ := metainfo.Load(bytes.NewReader(priv))
	privHash := privMI.HashInfoBytes().HexString()
	other := "0123456789abcdef0123456789abcdef01234567"
	for name, tc := range map[string]struct {
		refusePrivate bool
		resolveErr    error
		refuse        error
		req           func(h string) DirectRequest
		want          error
	}{
		"no hash":  {req: func(string) DirectRequest { return DirectRequest{FileIndex: 0} }, want: ErrInvalid},
		"bad hash": {req: func(string) DirectRequest { return DirectRequest{InfoHash: "xyz"} }, want: ErrInvalid},
		"magnet mismatch": {req: func(h string) DirectRequest {
			return DirectRequest{InfoHash: h, Magnet: "magnet:?xt=urn:btih:" + other}
		}, want: ErrInvalid},
		"negative index":     {req: func(h string) DirectRequest { return DirectRequest{InfoHash: h, FileIndex: -1} }, want: ErrInvalid},
		"index out of range": {req: func(h string) DirectRequest { return DirectRequest{InfoHash: h, FileIndex: 2} }, want: ErrNotReady},
		"not granted":        {refuse: errors.New("no grant"), req: func(h string) DirectRequest { return DirectRequest{InfoHash: h} }, want: ErrNotAllowed},
		"metadata unreachable": {resolveErr: errors.New("timeout"),
			req: func(h string) DirectRequest { return DirectRequest{InfoHash: h} }, want: ErrUnavailable},
		"private on a node that refuses them": {refusePrivate: true,
			req: func(string) DirectRequest { return DirectRequest{InfoHash: privHash} }, want: ErrPrivate},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDirectEnv(t, tc.refusePrivate, priv)
			e.resolver.err = tc.resolveErr
			e.svc.cfg.Authorizer = authz{refuse: tc.refuse}
			r := tc.req(e.hash.HexString())
			r.Account, r.Logical = "acct@example.com", "library"
			if _, err := e.svc.PublishDirect(ctx, 5, r); !errors.Is(err, tc.want) {
				t.Fatalf("err=%v, want %v", err, tc.want)
			}
			if list, _ := e.store.ForOwner(ctx, 5, 10, nil); len(list) != 0 {
				t.Fatalf("a refused request created %d intents", len(list))
			}
		})
	}
}

// Without a resolver the node does not offer direct publication at all.
func TestPublishDirectNeedsAResolver(t *testing.T) {
	e := newEnv(t, nil)
	if _, err := e.svc.PublishDirect(context.Background(), 5, DirectRequest{InfoHash: e.hash.HexString(), Account: "a@b.c", Logical: "l"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err=%v, want ErrUnsupported", err)
	}
}

func TestDisplayNameOf(t *testing.T) {
	for in, want := range map[string]string{
		"movie.mkv":             "movie.mkv",
		"  spaced.mkv  ":        "spaced.mkv",
		"a\x00b\nc.mkv":         "abc.mkv",
		"..":                    "",
		"":                      "",
		"with/slash.mkv":        "with_slash.mkv",
		string(make([]byte, 0)): "",
	} {
		if got := cleanDisplayName(in); got != want {
			t.Errorf("cleanDisplayName(%q)=%q, want %q", in, got, want)
		}
	}
	long := cleanDisplayName(string(bytes.Repeat([]byte("é"), 2000)))
	if !publicationintent.ValidDisplayName(long) {
		t.Fatalf("a long name is truncated to a valid one, got %d runes", len([]rune(long)))
	}
}

// The magnet the node resolves carries only the infohash and the public
// trackers: no x.pe peers and no tracker on a private address (the main
// client would contact them), and no tracker at all on a node that refuses
// private torrents (a private tracker's URL carries the passkey).
func TestPublishDirectResolvesASanitizedMagnet(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		e := newDirectEnv(t, refuse)
		var seen []string
		e.resolver.seen = &seen
		e.svc.cfg.TrackerAllowed = func(_ context.Context, tr string) bool { return tr == "udp://tracker.example:6969" }
		h := e.hash.HexString()
		magnet := "magnet:?xt=urn:btih:" + h + "&dn=pack&x.pe=127.0.0.1:1&tr=http%3A%2F%2F192.168.0.100%3A8989%2Fx&tr=udp%3A%2F%2Ftracker.example%3A6969&tr=udp%3A%2F%2Ftracker.example%3A6969"
		if _, err := e.svc.PublishDirect(context.Background(), 5, DirectRequest{Magnet: magnet, FileIndex: 0, Account: "a@b.c", Logical: "l"}); err != nil {
			t.Fatal(err)
		}
		want := "magnet:?xt=urn:btih:" + h + "&tr=udp%3A%2F%2Ftracker.example%3A6969"
		if refuse {
			want = "magnet:?xt=urn:btih:" + h
		}
		if len(seen) != 1 || seen[0] != want {
			t.Fatalf("refusePrivate=%t: resolved %v, want %q", refuse, seen, want)
		}
	}
}

// Asking again for a publication the user cancelled runs it again instead
// of returning the cancelled one as if it had been created.
func TestPublishDirectRestagesACancelledPublication(t *testing.T) {
	e := newDirectEnv(t, false)
	ctx := context.Background()
	req := DirectRequest{InfoHash: e.hash.HexString(), FileIndex: 1, Account: "acct@example.com", Logical: "library"}
	in, err := e.svc.PublishDirect(ctx, 5, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.Cancel(ctx, 5, in.ID); err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.PublishDirect(ctx, 5, req)
	if err != nil || again.ID != in.ID || again.State != publicationintent.Staged {
		t.Fatalf("retry: %+v err=%v, want the same intent staged again", again, err)
	}
}

// An edge node publishes only from the swarm: the completed downloads it
// sees in the shared database live on the primary's disk.
func TestPublishDownloadOnADirectOnlyNode(t *testing.T) {
	e := newEnv(t, nil)
	e.svc.cfg.DirectOnly = true
	if _, err := e.svc.PublishDownload(context.Background(), 5, 1, "acct@example.com", "library"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err=%v, want ErrUnsupported", err)
	}
}

func TestPackDir(t *testing.T) {
	var h metainfo.Hash
	if err := h.FromHexString("0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatal(err)
	}
	pack := &metainfo.Info{Name: "Show S01", Files: []metainfo.FileInfo{
		{Path: []string{"e01.mkv"}},
		{Path: []string{"Season 1", "Extras", "sample.mkv"}},
		{Path: []string{"..", "\x00", "back\\slash", "x.nfo"}},
		{Path: []string{strings.Repeat("d", 1000), strings.Repeat("e", 1000), strings.Repeat("f", 1000), strings.Repeat("g", 1000), strings.Repeat("h", 1000), "y"}},
		{Path: []string{strings.Repeat("d", 1000), strings.Repeat("e", 1000), strings.Repeat("f", 1000), strings.Repeat("g", 1000), strings.Repeat("i", 1000), "y"}},
	}}
	const top = "Show S01 [01234567]"
	for idx, want := range map[int]string{
		0:  top,
		1:  top + "/Season 1/Extras",
		2:  top + "/_/_/back_slash",
		-1: "",
		5:  "",
	} {
		if got := packDir(pack, h, idx); got != want {
			t.Errorf("packDir(%d) = %q, want %q", idx, got, want)
		}
	}
	// Over the schema bound: the torrent folder plus a digest of the
	// directories, distinct per directory.
	long3, long4 := packDir(pack, h, 3), packDir(pack, h, 4)
	if !strings.HasPrefix(long3, top+"/") || long3 == long4 || !publicationintent.ValidRemoteDir(long3) || strings.Count(long3, "/") != 1 {
		t.Errorf("over-long dirs = %q, %q", long3, long4)
	}
	if got := packDir(&metainfo.Info{Name: "movie.mkv", Length: 5}, h, 0); got != "" {
		t.Errorf("single-file torrent dir = %q, want the destination root", got)
	}
	if got := packDir(&metainfo.Info{Name: "..", Files: []metainfo.FileInfo{{Path: []string{"a"}}}}, h, 0); got != "_ [01234567]" {
		t.Errorf("unusable torrent name = %q", got)
	}
	// Two torrents with one name get two folders; a long name keeps the suffix.
	var other metainfo.Hash
	other[0] = 0xff
	if packDir(pack, h, 0) == packDir(pack, other, 0) {
		t.Error("two torrents sharing a name share a folder")
	}
	long := packFolderName(strings.Repeat("n", 2000), h)
	if !strings.HasSuffix(long, " [01234567]") || !publicationintent.ValidDisplayName(long) {
		t.Errorf("long name folder = %d runes", len([]rune(long)))
	}
}

func TestLocalSourceReadsOnlyCompletedDownloadSources(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	if h, i, ok := LocalSource("torrent/" + hash + "/12"); !ok || h != hash || i != 12 {
		t.Fatalf("got %q %d %t", h, i, ok)
	}
	for _, bad := range []string{"swarm/" + hash + "/1", "torrent/" + hash, "torrent/" + hash + "/x", "torrent/" + hash + "/-1", "torrent/short/1", ""} {
		if _, _, ok := LocalSource(bad); ok {
			t.Errorf("%q read as a completed-download source", bad)
		}
	}
}
