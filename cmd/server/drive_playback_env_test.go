package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/subtitles"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// driveFiles are the files of the torrent under test, in torrent order.
var driveFiles = []string{"big.bin", "book.epub", "comic.cbz", "movie.mkv", "movie.srt", "pack.zip", "song.mp3"}

func fileAt(name string) int {
	for i, f := range driveFiles {
		if f == name {
			return i
		}
	}
	panic(name)
}

const bigSize = 48 << 20

var driveMedia struct {
	once sync.Once
	dir  string
	err  error
}

// driveMediaDir makes the files once per test binary, with a real ffmpeg.
func driveMediaDir(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("ffmpeg is required in CI: the playback routes would go untested")
		}
		t.Skip("ffmpeg not found")
	}
	driveMedia.once.Do(func() { driveMedia.dir, driveMedia.err = makeDriveMedia() })
	if driveMedia.err != nil {
		t.Fatal(driveMedia.err)
	}
	if _, err := transcode.Probe(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	return driveMedia.dir
}

func makeDriveMedia() (string, error) {
	dir, err := os.MkdirTemp("", "drive-media")
	if err != nil {
		return "", err
	}
	at := func(name string) string { return filepath.Join(dir, name) }
	const srt = "1\n00:00:00,000 --> 00:00:05,000\nlegenda secreta\n"
	steps := []func() error{
		func() error { return os.WriteFile(at("movie.srt"), []byte(srt), 0o600) },
		func() error { // sparse: only its length matters
			f, err := os.Create(at("big.bin"))
			if err != nil {
				return err
			}
			defer func() { _ = f.Close() }()
			return f.Truncate(bigSize)
		},
		func() error {
			return ffmpegMake("-f", "lavfi", "-i", "testsrc=size=320x180:rate=10:duration=8", "-f", "lavfi", "-i", "sine=duration=8", "-i", at("movie.srt"),
				"-map", "0", "-map", "1", "-map", "2", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-c:a", "aac", "-c:s", "srt", at("movie.mkv"))
		},
		func() error {
			return ffmpegMake("-f", "lavfi", "-i", "testsrc=size=64x64:duration=1", "-frames:v", "1", at("cover.jpg"))
		},
		func() error {
			return ffmpegMake("-f", "lavfi", "-i", "sine=duration=2", "-i", at("cover.jpg"), "-map", "0", "-map", "1", "-c:v", "copy",
				"-disposition:v", "attached_pic", "-metadata", "title=Segredo", "-id3v2_version", "3", at("song.mp3"))
		},
		func() error { return zipMake(at("pack.zip"), map[string]string{"a.txt": "conteudo"}) },
		func() error {
			cover, err := os.ReadFile(at("cover.jpg"))
			if err != nil {
				return err
			}
			return zipMake(at("comic.cbz"), map[string]string{"1.jpg": string(cover)})
		},
		func() error {
			return zipMake(at("book.epub"), map[string]string{
				"META-INF/container.xml": `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="o.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
				"o.opf": `<package xmlns="http://www.idpf.org/2007/opf"><metadata><title>L</title></metadata><manifest>` +
					`<item id="c" href="c.xhtml" media-type="application/xhtml+xml"/><item id="s" href="s.css" media-type="text/css"/></manifest><spine><itemref idref="c"/></spine></package>`,
				"c.xhtml": `<html><body>capitulo</body></html>`,
				"s.css":   `p{}`,
			})
		},
		func() error { return os.Remove(at("cover.jpg")) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func ffmpegMake(args ...string) error {
	out, err := exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("ffmpeg: %w: %s", err, out)
	}
	return nil
}

func zipMake(path string, entries map[string]string) error {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := z.Create(name)
		if err != nil {
			return err
		}
		if _, err := io.WriteString(w, body); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

func copyDriveFile(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	// A link is the same file to every reader, and big.bin stays sparse.
	if err := os.Link(src, dst); err != nil {
		t.Fatal(err)
	}
}

// driveEnv is the real router over a torrent seeded from a "Drive mount":
// ana seeds it and holds a grant, bia and caio have none, root administers.
type driveEnv struct {
	*activeEnv
	t     *testing.T
	media string
	mount string // seed_path of the destination
	pack  string // the torrent's folder on the mount
	hash  string
	data  string // piece cache of the last streamer made
	mi    []byte
	seeds map[int]int // file → downloads row
}

func newDriveEnv(t *testing.T, mutate ...func(*appDeps)) *driveEnv {
	t.Helper()
	e := &driveEnv{t: t, media: driveMediaDir(t), mount: filepath.Join(t.TempDir(), "drive"), seeds: map[int]int{}}
	e.pack = filepath.Join(e.mount, "Pack")
	for _, name := range driveFiles {
		copyDriveFile(t, filepath.Join(e.media, name), filepath.Join(e.pack, name))
	}
	info := metainfo.Info{PieceLength: 1 << 20}
	if err := info.BuildFromFilePath(e.pack); err != nil {
		t.Fatal(err)
	}
	private := true // never announced to the DHT
	info.Private = &private
	raw, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: raw}
	e.hash = mi.HashInfoBytes().HexString()
	var out bytes.Buffer
	if err := mi.Write(&out); err != nil {
		t.Fatal(err)
	}
	e.mi = out.Bytes()

	wire := func(deps *appDeps) {
		deps.streamSrv = e.streamer(deps)
		deps.streamSrv.SetFileLayoutResolver(completedLayoutResolver(deps.downloadsStore))
		deps.streamSrv.SetFilePathResolver(completedFileResolver(deps, deps.downloadsStore))
	}
	e.activeEnv = newActiveEnv(t, append([]func(*appDeps){wire}, mutate...)...)
	e.sql(`INSERT INTO publication_drive_destinations (account_id, logical_id, folder_id, seed_path) VALUES ('acct','lib','folder',$1)`, e.mount)
	e.grant("ana", "lib")
	return e
}

// streamer is a private one, which knows the torrent and reaches nobody.
func (e *driveEnv) streamer(deps *appDeps) *streamer.Streamer {
	e.t.Helper()
	dir := e.t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".metainfo"), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".metainfo", e.hash+".torrent"), e.mi, 0o600); err != nil {
		e.t.Fatal(err)
	}
	s, err := streamer.NewOfflineForTesting(dir)
	if err != nil {
		e.t.Fatal(err)
	}
	cache, err := streamer.NewMetadataCache(deps.db)
	if err != nil {
		e.t.Fatal(err)
	}
	s.SetMetadataCache(cache)
	e.data = dir
	e.t.Cleanup(s.Close)
	return s
}

func (e *driveEnv) sql(query string, args ...any) {
	e.t.Helper()
	if _, err := e.deps.db.ExecContext(e.t.Context(), query, args...); err != nil {
		e.t.Fatalf("%s: %v", query, err)
	}
}

func (e *driveEnv) grant(who, logical string) {
	e.t.Helper()
	e.sql(`INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1,'acct',$2) ON CONFLICT DO NOTHING`, e.ids[who], logical)
}

func (e *driveEnv) revoke(who string) {
	e.t.Helper()
	e.sql(`DELETE FROM publication_drive_grants WHERE user_id = $1`, e.ids[who])
}

// seed records ana's keep_seeding rows, linked to verified publications, as the
// reconciler does, and opens the torrent over the Drive files.
func (e *driveEnv) seed() {
	e.t.Helper()
	for i, name := range driveFiles {
		d, err := e.deps.downloadsStore.CreateSeedingFromFile(e.t.Context(), downloads.Download{UserID: e.ids["ana"], InfoHash: e.hash, FileIndex: i,
			FilePath: filepath.Join(e.pack, name), FileSize: 1, Name: name, Magnet: e.magnet()})
		if err != nil {
			e.t.Fatal(err)
		}
		e.seeds[i] = d.ID
		e.intent(fmt.Sprintf("pub-%d", i), "lib", d.ID)
	}
	e.activate(e.t)
}

func (e *driveEnv) intent(id, logical string, row int) {
	e.t.Helper()
	const digest = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	e.sql(`INSERT INTO publication_intents (id, idempotency_key, owner_id, source_node_id, source_path, asset_id, asset_version, destination_id,
		target_account_id, content_size, content_digest_algorithm, content_digest, state, revision, display_name, seed_requested, remote_account_id,
		remote_object_id, remote_version, verification_method, verification_algorithm, verification_digest, verified_at, seed_download_id)
		VALUES ($1, 'key-'||$1, $2, 'node-a', 'swarm/x/'||$1, 'asset-'||$1, 'v1', $3, 'acct', 5, 'sha256', $4, 'remote_verified', 1, 'x', true,
		'acct', 'obj-'||$1, 'rev', 'exact_version_full_read', 'sha256', $4, now(), $5)`, id, e.ids["ana"], logical, digest, row)
}

func (e *driveEnv) magnet() string { return "magnet:?xt=urn:btih:" + e.hash }

func (e *driveEnv) activate(t *testing.T) {
	t.Helper()
	openTorrent(t, e.deps.streamSrv, e.hash)
	if !e.deps.streamSrv.IsRelocated(metainfo.NewHashFromHex(e.hash)) {
		t.Fatal("the fixture does not read the Drive copy")
	}
}

func openTorrent(t *testing.T, s *streamer.Streamer, hash string) {
	t.Helper()
	if _, err := s.EnsureActive(t.Context(), "magnet:?xt=urn:btih:"+hash); err != nil {
		t.Fatal(err)
	}
	if err := s.RecheckAllFiles(t.Context(), metainfo.NewHashFromHex(hash)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the last verdict is published after its hash
}

// cachePieces leaves the whole torrent in the node's piece cache and opens it.
func (e *driveEnv) cachePieces() {
	e.t.Helper()
	for _, name := range driveFiles {
		copyDriveFile(e.t, filepath.Join(e.media, name), filepath.Join(e.data, "Pack", name))
	}
	openTorrent(e.t, e.deps.streamSrv, e.hash)
}

// unseed is what stopping a seed leaves: no row and no link.
func (e *driveEnv) unseed() {
	e.t.Helper()
	e.sql(`UPDATE publication_intents SET seed_download_id = NULL, seed_requested = false`)
	e.sql(`DELETE FROM downloads WHERE keep_seeding`)
}

func (e *driveEnv) url(name string) string {
	return fmt.Sprintf("/api/stream/%s/%d", e.hash, fileAt(name))
}

func (e *driveEnv) get(who, path string) (int, string) {
	e.t.Helper()
	return e.do(e.t, call{who, http.MethodGet, path, ""})
}

func (e *driveEnv) plays(who string) bool {
	e.t.Helper()
	code, body := e.get(who, e.url("movie.srt"))
	switch {
	case code == http.StatusOK && strings.Contains(body, "legenda secreta"):
		return true
	case code == http.StatusForbidden && strings.Contains(body, "Drive destination"):
		return false
	}
	e.t.Fatalf("%s: %d %.200s", who, code, body)
	return false
}

func (e *driveEnv) wantPlays(when string, want map[string]bool) {
	e.t.Helper()
	for who, ok := range want {
		if got := e.plays(who); got != ok {
			e.t.Errorf("%s: %s plays = %v, want %v", when, who, got, ok)
		}
	}
}

// withOptionalRoutes mounts what a full installation has.
func withOptionalRoutes(t *testing.T) func(*appDeps) {
	return func(deps *appDeps) {
		deps.subtitleClient = subtitles.New("", "", "", t.TempDir()) // no key: disabled, reaches nobody
		initSubtitlesAuto(deps)
		if !deps.cfg.IsEdge() && (deps.subtitlesAuto == nil || deps.hlsMgr == nil) {
			t.Fatal("the optional routes are not mounted")
		}
	}
}

func hashOf(hex string) metainfo.Hash { return metainfo.NewHashFromHex(hex) }

func contentURL(e *driveEnv, route, name string) string {
	return fmt.Sprintf("/api/stream/%s/%s/%d", route, e.hash, fileAt(name))
}
