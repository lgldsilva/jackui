package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/publicationbridge"
)

// The server has to be told about the private folders at each of these places;
// every test first shows what happens to a folder that is not private.

const insertPrivateDest = `INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path, per_user) VALUES ('acct', 'privado', 'f2', $1, true)`

// startRoots starts them as main does, and stops them with the test.
func startRoots(t *testing.T, deps *appDeps) {
	t.Helper()
	before := len(deps.cleanup)
	initPrivateRoots(deps)
	started := deps.cleanup[before:]
	t.Cleanup(func() {
		for _, stop := range started {
			stop()
		}
		privateroots.Default.Replace(nil)
	})
}

func TestBootLearnsThePrivateFolders(t *testing.T) {
	e := newActiveEnv(t, func(deps *appDeps) {
		private := deps.localBrowser.Config()[1]
		deps.localBrowser.SetMounts([]config.ExternalMount{private, {Name: "Parent", Path: filepath.Dir(private.Path)}})
	})
	parent := call{"bia", "GET", "/api/local/list?mount=Parent", ""}
	name := `"` + filepath.Base(e.private) + `"`
	if body := e.want(t, parent, 200); !strings.Contains(body, name) {
		t.Fatalf("a common folder is listed: %s", body)
	}
	if _, err := e.deps.db.ExecContext(t.Context(), insertPrivateDest, e.private); err != nil {
		t.Fatal(err)
	}
	startRoots(t, e.deps)
	if body := e.want(t, parent, 200); strings.Contains(body, name) {
		t.Errorf("the parent mount shows the private folder: %s", body)
	}
}

func TestActiveListHidesPrivateCopies(t *testing.T) {
	e := newDriveEnv(t)
	private := filepath.Join(e.private, "ana", "Films", "movie.mkv")
	copyDriveFile(t, filepath.Join(e.media, "movie.mkv"), private)
	if _, err := e.deps.downloadsStore.CreateLinked(t.Context(), downloads.Download{UserID: e.ids["ana"], InfoHash: e.hash, FileIndex: fileAt("movie.mkv"), Name: "movie.mkv", Magnet: e.magnet()}, private, 1); err != nil {
		t.Fatal(err)
	}
	openTorrent(t, e.deps.streamSrv, e.hash)
	e.sql(insertPrivateDest, e.private)
	startRoots(t, e.deps)
	for who, want := range map[string]bool{"ana": true, "bia": false} {
		if body := e.want(t, call{who, "GET", "/api/stream/active", ""}, 200); strings.Contains(body, e.hash) != want {
			t.Errorf("%s: %s, want shown = %v", who, body, want)
		}
	}
}

func TestBootNeverMovesPrivateFolders(t *testing.T) {
	e := newActiveEnv(t)
	e.deps.cfg.Auth.AdminUsername = "root"
	gone, moved := filepath.Join(e.private, "deleted-account"), filepath.Join(e.private, "root", "deleted-account")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	privateroots.Default.Replace([]string{e.private})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	migrateUserSubpathMounts(e.deps)
	if _, err := os.Stat(gone); err != nil {
		t.Errorf("the folder of a deleted account moved: %v", err)
	}
	privateroots.Default.Replace(nil)
	migrateUserSubpathMounts(e.deps)
	if _, err := os.Stat(moved); err != nil {
		t.Errorf("a common mount adopts it: %v", err)
	}
}

func TestPublicationsKnowTheUserFolder(t *testing.T) {
	deps := authedDeps(t)
	id, err := deps.authStore.CreateUser(t.Context(), "Rafaella", "pw-123456789", "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deps.db.ExecContext(t.Context(), insertPrivateDest, "/mnt/privado"); err != nil {
		t.Fatal(err)
	}
	if _, err := deps.db.ExecContext(t.Context(), `INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1, 'acct', 'privado')`, id); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	hash := writeMetainfo(t, dir)
	dls, err := downloads.New(deps.db)
	if err != nil {
		t.Fatal(err)
	}
	d, err := dls.CreateLinked(t.Context(), downloads.Download{UserID: id, InfoHash: hash, Name: "a.bin", Magnet: "magnet:?xt=urn:btih:" + hash}, "/bulk/a.bin", 4)
	if err != nil {
		t.Fatal(err)
	}
	deps.cfg.Publication = publicationCfg(t)
	st, err := openPublicationStores(deps.db, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	svc, _, err := newPublicationRequests(deps.db, deps.cfg, publicationbridge.DirMetainfo{Dir: dir}, st, requestDeps{torrents: &fakeTorrents{}})
	if err != nil {
		t.Fatal(err)
	}
	if in, err := svc.PublishDownload(t.Context(), int64(id), d.ID, "acct", "privado"); err != nil || in.RemoteDir != "Rafaella" {
		t.Errorf("dir = %q (%v), want Rafaella", in.RemoteDir, err)
	}
}

func writeMetainfo(t *testing.T, dir string) string {
	t.Helper()
	raw, err := bencode.Marshal(metainfo.Info{Name: "a.bin", Length: 4, PieceLength: 1 << 14, Pieces: make([]byte, 20)})
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: raw}
	hash := mi.HashInfoBytes().HexString()
	f, err := os.Create(filepath.Join(dir, hash+".torrent"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := mi.Write(f); err != nil {
		t.Fatal(err)
	}
	return hash
}
