package watchfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/torrentcap"
)

func readFrom(t *testing.T, name string, data []byte) (Item, error) {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, name), data)
	allowed := func(_ context.Context, u string) bool { return !strings.Contains(u, "lan") }
	return readItem(context.Background(), openRoot(t, dir), name, allowed)
}

func TestReadItemTorrent(t *testing.T) {
	doc, hash := torrentDoc(t, "Pack", 3, "http://tracker.example/announce?passkey=SECRET", "http://lan.local/a")
	it, err := readFrom(t, "x.torrent", doc)
	if err != nil {
		t.Fatal(err)
	}
	if it.InfoHash != hash || it.Name != "Pack" || it.FileCount != 3 || it.TotalSize != 6 || it.Meta == nil || it.DocSize != int64(len(doc)) {
		t.Fatalf("item %+v", it)
	}
	if !strings.HasPrefix(it.Magnet, "magnet:?xt=urn:btih:"+hash) || !strings.Contains(it.Magnet, "tracker.example") || strings.Contains(it.Magnet, "lan.local") {
		t.Fatalf("magnet %q must keep only allowed trackers", it.Magnet)
	}
	single, _ := torrentDoc(t, "movie.mkv", 1)
	if it, err := readFrom(t, "y.TORRENT", single); err != nil || it.FileCount != 1 || it.TotalSize != 1000 {
		t.Fatalf("single %+v %v", it, err)
	}
}

func TestReadItemTorrentFailures(t *testing.T) {
	if _, err := readFrom(t, "x.torrent", []byte("garbage")); !isReason(err, ReasonInvalidTorrent) {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := readFrom(t, "x.torrent", []byte("d4:infoi3ee")); !isReason(err, ReasonInvalidTorrent) {
		t.Fatalf("bad info: %v", err)
	}
	big := make([]byte, torrentcap.MaxBytes+1)
	if _, err := readFrom(t, "x.torrent", big); !isReason(err, ReasonTooLarge) {
		t.Fatalf("too large: %v", err)
	}
}

func TestReadItemMagnet(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	body := "\ufeff  magnet:?xt=urn:btih:" + strings.ToUpper(h) + "&dn=My+Show&tr=http%3A%2F%2Ft.example%2Fa&tr=http%3A%2F%2Flan.local%2Fa&x.pe=10.0.0.1:1\r\n\r\n"
	it, err := readFrom(t, "a.magnet", []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if it.InfoHash != h || it.Name != "My Show" || it.Meta != nil || !strings.Contains(it.Magnet, "t.example") ||
		strings.Contains(it.Magnet, "lan.local") || strings.Contains(it.Magnet, "x.pe") {
		t.Fatalf("magnet item %+v", it)
	}
	if it, err := readFrom(t, "b.magnet", []byte("magnet:?xt=urn:btih:"+h)); err != nil || it.Name != h {
		t.Fatalf("no dn: %+v %v", it, err)
	}
	for name, bad := range map[string]string{
		"empty":      "  \n",
		"two lines":  "magnet:?xt=urn:btih:" + h + "\nmagnet:?xt=urn:btih:" + h,
		"not magnet": "http://example/x.torrent",
		"no hash":    "magnet:?dn=x",
		"oversized":  "magnet:?xt=urn:btih:" + h + "&dn=" + strings.Repeat("a", maxMagnetBytes),
	} {
		if _, err := readFrom(t, "c.magnet", []byte(bad)); !isReason(err, ReasonInvalidMagnet) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestReadItemRefusesSymlinksAndNonRegular(t *testing.T) {
	dir := t.TempDir()
	doc, _ := torrentDoc(t, "Pack", 2)
	outside := filepath.Join(t.TempDir(), "real.torrent")
	writeFile(t, outside, doc)
	if err := os.Symlink(outside, filepath.Join(dir, "link.torrent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "d.torrent"), 0o755); err != nil {
		t.Fatal(err)
	}
	root := openRoot(t, dir)
	if _, err := readItem(context.Background(), root, "link.torrent", allowAll); err == nil {
		t.Fatalf("symlink must not be read: %v", err)
	}
	if _, err := readItem(context.Background(), root, "d.torrent", allowAll); !isReason(err, ReasonInvalidTorrent) {
		t.Fatalf("directory: %v", err)
	}
	if _, err := readItem(context.Background(), root, "missing.torrent", allowAll); err == nil {
		t.Fatal("missing file must error")
	}
}

func isReason(err error, r Reason) bool {
	var ie itemError
	if !errors.As(err, &ie) {
		return false
	}
	return r == "" || ie.reason == r
}
