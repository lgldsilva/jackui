package local

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/localstream"
)

// decryptedSource serves one encrypted file over loopback HTTP so consumers
// that accept only a path/URL (ffprobe, ffmpeg thumbnails, subtitle extraction)
// can read plaintext without ever touching the mount's ciphertext. Range is
// supported; each request opens a fresh decrypted handle, so concurrent seeks
// from ffmpeg do not share a cursor. The listener is bound to 127.0.0.1 on an
// ephemeral port, so nothing outside the container can reach it.
type decryptedSource struct {
	srv   *http.Server
	url   string
	token string
}

// serveDecryptedMount starts a loopback source for rel inside mount.
func serveDecryptedMount(b *lb.Browser, mount, rel, username string) (*decryptedSource, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	token, terr := cryptToken()
	if terr != nil {
		_ = ln.Close()
		return nil, terr
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The listener is loopback-only, but another process in the container's
		// network namespace could reach it; require the per-source token.
		if r.URL.Query().Get("t") != token {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}
		rc, _, oerr := b.OpenFileFor(mount, rel, username)
		if oerr != nil {
			code := http.StatusInternalServerError
			if errors.Is(oerr, fs.ErrNotExist) {
				code = http.StatusNotFound
			}
			http.Error(w, http.StatusText(code), code)
			return
		}
		defer rc.Close()
		// ServeContent learns the size by seeking to the end; the decrypted view
		// answers from the container header.
		http.ServeContent(w, r, "media", time.Time{}, rc)
	})
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	// Plain HTTP is deliberate: the listener is bound to 127.0.0.1, guarded by a
	// per-source random token, and its only client is a local ffmpeg/ffprobe.
	url := "http://" + ln.Addr().String() + "/media?t=" + token // NOSONAR: loopback-only, see above
	return &decryptedSource{srv: srv, token: token, url: url}, nil
}

// cryptToken returns the per-source access token.
func cryptToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// URL is the loopback media URL.
func (d *decryptedSource) URL() string { return d.url }

// Close stops the loopback server.
func (d *decryptedSource) Close() {
	if d != nil && d.srv != nil {
		_ = d.srv.Close()
	}
}

// noRelease is the release func of a source that holds nothing open.
func noRelease() {
	// A plaintext path (or a failed setup) has no loopback server to stop.
}

// probeSource returns what ffprobe should read: the loopback URL for an
// encrypted mount, the disk path otherwise. The returned close func must run
// after probing.
func probeSource(b *lb.Browser, mount, rel, username string) (string, func(), error) {
	if !b.MountEncrypted(mount) {
		abs, err := b.ResolvePath(mount, rel)
		return abs, noRelease, err
	}
	src, err := serveDecryptedMount(b, mount, rel, username)
	if err != nil {
		return "", noRelease, err
	}
	return src.URL(), src.Close, nil
}

// serveEncryptedFile streams an encrypted file to the browser with Range
// support. It mirrors serveLocalFileMetered, but the handle is the decrypted
// view; a read-ahead Session still meters throughput when reg is present.
func serveEncryptedFile(c *gin.Context, b *lb.Browser, reg *localstream.Registry, mount, path, rel, user string) {
	rc, size, err := b.OpenFileFor(mount, path, user)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, fs.ErrNotExist) {
			status = http.StatusNotFound
		}
		httpshared.RespondError(c, status, err)
		return
	}
	name := filepath.Base(path)
	if reg != nil {
		key := transferKeyDirect(mount, rel)
		sess := reg.OpenSolo(key, rc, size)
		defer reg.Release(key, sess)
		http.ServeContent(c.Writer, c.Request, name, time.Time{}, sess)
		return
	}
	defer rc.Close()
	http.ServeContent(c.Writer, c.Request, name, time.Time{}, rc)
}
