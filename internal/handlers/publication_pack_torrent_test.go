package handlers

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/streamer"
)

const packTorrentKey = "0123456789abcdef0123456789abcdef"

type fakePackTorrents struct {
	old    metainfo.Hash
	owner  int64
	undone bool
	err    error
}

func (f *fakePackTorrents) SaveReplacement(old metainfo.Hash, owner int64, _ *metainfo.MetaInfo) (bool, error) {
	f.old, f.owner = old, owner
	return f.undone, f.err
}

type brokenGrants struct{}

func (brokenGrants) GrantedTo(context.Context, int64) ([]publicationdrive.UserDestination, error) {
	return nil, errors.New("db down")
}

// noPack is an owner without the pack.
type noPack struct{ *fakePacks }

func (noPack) PackPage(context.Context, int64, publicationintent.PackKey, publicationintent.PackFilter, int, int, []string) ([]publicationintent.Intent, error) {
	return nil, nil
}

func sendTorrent(t *testing.T, deps PublicationUserDeps, hash, logical string, file []byte) (int, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	deps.Publisher, deps.Intents = &fakePublisher{}, &fakeOwnerIntents{}
	deps.UserOf = func(*gin.Context) (int64, bool) { return 5, true }
	RegisterPublicationUser(r.Group("/api"), deps)
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("accountId", "acct")
	_ = form.WriteField("logicalId", logical)
	if file != nil {
		part, _ := form.CreateFormFile("file", "new.torrent")
		_, _ = part.Write(file)
	}
	_ = form.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/publication/packs/"+hash+"/torrent", &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestReplacePackTorrent(t *testing.T) {
	doc, err := bencode.Marshal(metainfo.MetaInfo{InfoBytes: []byte("de"), Announce: "https://t.test/" + packTorrentKey})
	if err != nil {
		t.Fatal(err)
	}
	const lib = "lib-5" // what fakeGranted grants user 5
	for name, tc := range map[string]struct {
		hash, logical string
		file          []byte
		packs         PublicationPacks
		saver         *fakePackTorrents
		broken        bool
		code          int
		says          string
	}{
		"accepted":          {packTestHash, lib, doc, &fakePacks{}, &fakePackTorrents{}, false, 200, `"undone":false`},
		"undone":            {packTestHash, lib, doc, &fakePacks{}, &fakePackTorrents{undone: true}, false, 200, `"undone":true`},
		"off the primary":   {packTestHash, lib, doc, &fakePacks{}, nil, false, 409, "main server"},
		"no file":           {packTestHash, lib, nil, &fakePacks{}, &fakePackTorrents{}, false, 400, "file is required"},
		"bad hash":          {"zz", lib, doc, &fakePacks{}, &fakePackTorrents{}, false, 400, errInvalidPack},
		"no grant":          {packTestHash, "other", doc, &fakePacks{}, &fakePackTorrents{}, false, 403, "not allowed"},
		"grants unreadable": {packTestHash, lib, doc, &fakePacks{}, &fakePackTorrents{}, true, 500, "error"},
		"somebody else's":   {packTestHash, lib, doc, noPack{&fakePacks{}}, &fakePackTorrents{}, false, 404, "pack not found"},
		"pack unreadable":   {packTestHash, lib, doc, &fakePacks{err: errors.New("db down")}, &fakePackTorrents{}, false, 500, "error"},
		"not a torrent":     {packTestHash, lib, []byte("junk"), &fakePacks{}, &fakePackTorrents{}, false, 400, "invalid .torrent"},
		"other files":       {packTestHash, lib, doc, &fakePacks{}, &fakePackTorrents{err: streamer.ErrReplacementMismatch}, false, 400, "same files"},
		"already open":      {packTestHash, lib, doc, &fakePacks{}, &fakePackTorrents{err: streamer.ErrReplacementActive}, false, 409, "already open"},
		"disk full":         {packTestHash, lib, doc, &fakePacks{}, &fakePackTorrents{err: errors.New("no space")}, false, 500, "error"},
	} {
		t.Run(name, func(t *testing.T) {
			deps := PublicationUserDeps{Destinations: fakeGranted{}, Packs: tc.packs}
			if tc.broken {
				deps.Destinations = brokenGrants{}
			}
			if tc.saver != nil {
				deps.PackTorrents = tc.saver
			}
			code, body := sendTorrent(t, deps, tc.hash, tc.logical, tc.file)
			if code != tc.code || !strings.Contains(body, tc.says) {
				t.Fatalf("%d %s, want %d with %q", code, body, tc.code, tc.says)
			}
			if strings.Contains(body, packTorrentKey) || strings.Contains(body, "no space") {
				t.Errorf("the answer leaks: %s", body)
			}
			if code == 200 && (tc.saver.owner != 5 || tc.saver.old.HexString() != packTestHash) {
				t.Errorf("saved for owner %d, torrent %s", tc.saver.owner, tc.saver.old)
			}
		})
	}
}

func (f *fakePackTorrents) ReplacementStatus(old metainfo.Hash, owner int64) string {
	f.old, f.owner = old, owner
	return "incomplete"
}

func TestPackListsReplacementForCaller(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	saver := &fakePackTorrents{}
	RegisterPublicationUser(r.Group("/api"), PublicationUserDeps{
		Publisher: &fakePublisher{}, Intents: &fakeOwnerIntents{}, Destinations: fakeGranted{},
		Packs: &fakePacks{}, PackTorrents: saver, UserOf: func(*gin.Context) (int64, bool) { return 5, true },
	})
	code, body := call(t, r, http.MethodGet, "/api/publication/packs", "")
	if code != 200 || saver.owner != 5 || saver.old.HexString() != packTestHash || !strings.Contains(body, `"replacementStatus":"incomplete"`) {
		t.Fatalf("owner %d, status %d %s", saver.owner, code, body)
	}
}
