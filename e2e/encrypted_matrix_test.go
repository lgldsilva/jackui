//go:build e2e

package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg" // thumbnails are JPEG
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Regression matrix for encrypted mounts (T034): the same local-library
// operations run against a plaintext fixture mount and an encrypted one. Over
// the API both must look identical (plaintext names, sizes and bytes); on disk
// the encrypted mount must never hold a plaintext name or plaintext content.
//
// The fixture mounts are configured on the server under test and their host
// directories handed to the suite (the suite inspects the disk directly, so it
// must run on the same host as the server):
//
//	E2E_PLAIN_MOUNT=<name>:<dir>      a plaintext mount
//	E2E_ENCRYPTED_MOUNT=<name>:<dir>  a mount in JACKUI_ENCRYPTED_MOUNTS
//
// A row whose variable is unset is skipped. scripts/e2e-smoke.sh sets both.

type fixtureMount struct {
	name, dir string
	encrypted bool
}

func fixtureFromEnv(t *testing.T, key string, encrypted bool) fixtureMount {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(key))
	name, dir, ok := strings.Cut(raw, ":")
	if !ok || name == "" || dir == "" {
		t.Skipf("%s not set (want <mount name>:<host dir>)", key)
	}
	return fixtureMount{name: name, dir: dir, encrypted: encrypted}
}

func fixtureRows() []struct {
	label, env string
	encrypted  bool
} {
	return []struct {
		label, env string
		encrypted  bool
	}{
		{"plaintext", "E2E_PLAIN_MOUNT", false},
		{"encrypted", "E2E_ENCRYPTED_MOUNT", true},
	}
}

// matrixRun is one row's state: a per-run token is embedded in every name and
// every content written, so "the token appears on disk" is the plaintext leak.
type matrixRun struct {
	m       fixtureMount
	token   string
	root    string // working folder inside the mount (relative)
	content []byte
}

func newMatrixRun(t *testing.T, m fixtureMount) *matrixRun {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	tok := "e2etok" + hex.EncodeToString(b)
	body := strings.Repeat(tok+" plaintext line for the encrypted-mount matrix\n", 64)
	return &matrixRun{m: m, token: tok, root: "matrix-" + tok, content: []byte(body)}
}

func (r *matrixRun) rel(parts ...string) string {
	return filepath.ToSlash(filepath.Join(append([]string{r.root}, parts...)...))
}

func (r *matrixRun) q(path string) string {
	return "mount=" + url.QueryEscape(r.m.name) + "&path=" + url.QueryEscape(path)
}

func TestEncryptedMountMatrix(t *testing.T) {
	for _, row := range fixtureRows() {
		t.Run(row.label, func(t *testing.T) {
			r := newMatrixRun(t, fixtureFromEnv(t, row.env, row.encrypted))
			t.Cleanup(func() { r.cleanup(t) })
			r.mkdir(t, "", r.root)
			r.uploadAndRead(t)
			r.textWrite(t)
			r.renameMoveDelete(t)
			r.thumbAndPreview(t)
			r.assertDisk(t)
		})
	}
}

// TestEncryptedMountCrossMove moves a file plaintext → encrypted and back: the
// destination's setting decides the transform (seal / decrypt), the bytes
// survive both ways and the encrypted side never holds the plaintext.
func TestEncryptedMountCrossMove(t *testing.T) {
	plain := newMatrixRun(t, fixtureFromEnv(t, "E2E_PLAIN_MOUNT", false))
	enc := &matrixRun{m: fixtureFromEnv(t, "E2E_ENCRYPTED_MOUNT", true), token: plain.token, root: plain.root, content: plain.content}
	t.Cleanup(func() { plain.cleanup(t); enc.cleanup(t) })
	name := "cross-" + plain.token + ".txt"
	plain.mkdir(t, "", plain.root)
	enc.mkdir(t, "", enc.root)
	plain.upload(t, plain.root, name, plain.content)

	plain.move(t, plain.m.name, plain.rel(name), enc.m.name, enc.root)
	enc.waitListed(t, enc.root, name)
	enc.assertFile(t, enc.rel(name), enc.content)
	plain.assertNotListed(t, plain.root, name)
	enc.assertDisk(t)

	enc.move(t, enc.m.name, enc.rel(name), plain.m.name, plain.root)
	plain.waitListed(t, plain.root, name)
	plain.assertFile(t, plain.rel(name), plain.content)
	enc.assertNotListed(t, enc.root, name)
}

// ─── operations ────────────────────────────────────────────────────────────

func (r *matrixRun) mkdir(t *testing.T, parent, name string) {
	t.Helper()
	body := fmt.Sprintf(`{"mount":%q,"parentPath":%q,"name":%q}`, r.m.name, parent, name)
	if st, resp := app.do(t, "POST", "/api/local/mkdir", body); st != http.StatusCreated {
		t.Fatalf("mkdir %s/%s: %d %s", parent, name, st, snippet(resp))
	}
}

func (r *matrixRun) uploadAndRead(t *testing.T) {
	name := "up-" + r.token + ".txt"
	r.upload(t, r.root, name, r.content)
	r.assertListed(t, r.root, name, int64(len(r.content)))
	r.assertFile(t, r.rel(name), r.content)
	r.assertRange(t, r.rel(name), 100, 299)
}

func (r *matrixRun) textWrite(t *testing.T) {
	t.Helper()
	path := r.rel("notes-" + r.token + ".md")
	text := "# " + r.token + "\n\nsaved through PUT /api/local/text\n"
	body := fmt.Sprintf(`{"mount":%q,"path":%q,"content":%q}`, r.m.name, path, text)
	if st, resp := app.do(t, "PUT", "/api/local/text", body); st != http.StatusOK {
		t.Fatalf("text write: %d %s", st, snippet(resp))
	}
	r.assertListed(t, r.root, filepath.Base(path), int64(len(text)))
	r.assertFile(t, path, []byte(text))
}

func (r *matrixRun) renameMoveDelete(t *testing.T) {
	t.Helper()
	oldName, newName, sub := "up-"+r.token+".txt", "ren-"+r.token+".txt", "sub-"+r.token
	body := fmt.Sprintf(`{"mount":%q,"path":%q,"newName":%q}`, r.m.name, r.rel(oldName), newName)
	if st, resp := app.do(t, "POST", "/api/local/rename", body); st != http.StatusOK {
		t.Fatalf("rename: %d %s", st, snippet(resp))
	}
	r.assertNotListed(t, r.root, oldName)
	r.assertFile(t, r.rel(newName), r.content)

	r.mkdir(t, r.root, sub)
	r.move(t, r.m.name, r.rel(newName), r.m.name, r.rel(sub))
	r.waitListed(t, r.rel(sub), newName)
	r.assertFile(t, r.rel(sub, newName), r.content)

	if st, resp := app.do(t, "DELETE", "/api/local/file?"+r.q(r.rel(sub, newName)), ""); st != http.StatusOK {
		t.Fatalf("delete: %d %s", st, snippet(resp))
	}
	r.assertNotListed(t, r.rel(sub), newName)
	if st, _ := app.do(t, "GET", "/api/local/file?"+r.q(r.rel(sub, newName)), ""); st == http.StatusOK {
		t.Fatal("deleted file still served")
	}
}

func (r *matrixRun) move(t *testing.T, srcMount, srcPath, dstMount, dstDir string) {
	t.Helper()
	body := fmt.Sprintf(`{"srcMount":%q,"srcPath":%q,"dstMount":%q,"dstPath":%q}`, srcMount, srcPath, dstMount, dstDir)
	if st, resp := app.do(t, "POST", "/api/local/move", body); st != http.StatusAccepted {
		t.Fatalf("move %s → %s: %d %s", srcPath, dstDir, st, snippet(resp))
	}
}

// thumbAndPreview: derived views either work on the plaintext or fail closed;
// they never hand out container bytes.
func (r *matrixRun) thumbAndPreview(t *testing.T) {
	t.Helper()
	img := "pic-" + r.token + ".png"
	r.upload(t, r.root, img, tinyPNG(t))
	st, body, _ := r.get(t, "/api/local/thumb?"+r.q(r.rel(img)), nil)
	switch st {
	case http.StatusOK:
		if _, _, err := image.Decode(bytes.NewReader(body)); err != nil {
			t.Fatalf("thumb 200 is not an image (ciphertext?): %v", err)
		}
	case http.StatusNoContent, http.StatusNotFound:
	default:
		t.Fatalf("thumb: unexpected %d %s", st, snippet(string(body)))
	}

	arc := "arc-" + r.token + ".zip"
	inner := r.token + " inner entry\n"
	r.upload(t, r.root, arc, zipWith(t, "inner.txt", inner))
	st, body, _ = r.get(t, "/api/preview/archive/entry?"+r.q(r.rel(arc))+"&name=inner.txt", nil)
	if st == http.StatusOK && string(body) != inner {
		t.Fatalf("archive preview served %q, want the plaintext entry", snippet(string(body)))
	}
	if st != http.StatusOK && st < 400 {
		t.Fatalf("archive preview: unexpected %d", st)
	}
}

func (r *matrixRun) cleanup(t *testing.T) {
	st, _, err := app.rawDo("DELETE", "/api/local/file?"+r.q(r.root), app.token, "")
	if err != nil || (st != http.StatusOK && st != http.StatusNotFound) {
		t.Logf("cleanup %s: status %d err %v", r.root, st, err)
	}
}

// ─── API assertions ────────────────────────────────────────────────────────

func (r *matrixRun) upload(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", name)
	if err == nil {
		_, err = fw.Write(data)
	}
	if err != nil || mw.Close() != nil {
		t.Fatalf("build multipart: %v", err)
	}
	st, body, _ := r.send(t, "POST", "/api/local/upload?"+r.q(dir), mw.FormDataContentType(), &buf, nil)
	if st != http.StatusCreated {
		t.Fatalf("upload %s: %d %s", name, st, snippet(string(body)))
	}
}

type listEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

func (r *matrixRun) list(t *testing.T, dir string) []listEntry {
	t.Helper()
	st, body := app.do(t, "GET", "/api/local/list?"+r.q(dir), "")
	if st != http.StatusOK {
		t.Fatalf("list %s: %d %s", dir, st, snippet(body))
	}
	var out []listEntry
	if err := jsonUnmarshal(body, &out); err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}
	return out
}

func (r *matrixRun) find(t *testing.T, dir, name string) (listEntry, bool) {
	t.Helper()
	for _, e := range r.list(t, dir) {
		if strings.Contains(e.Name, "e2etok") && !strings.Contains(e.Name, r.token) {
			t.Fatalf("listing shows a foreign/garbled name %q", e.Name)
		}
		if e.Name == name {
			return e, true
		}
	}
	return listEntry{}, false
}

func (r *matrixRun) assertListed(t *testing.T, dir, name string, size int64) {
	t.Helper()
	e, ok := r.find(t, dir, name)
	if !ok {
		t.Fatalf("%s not listed in %s (plaintext name expected)", name, dir)
	}
	if e.Size != size {
		t.Fatalf("%s listed size %d, want plaintext size %d", name, e.Size, size)
	}
}

func (r *matrixRun) assertNotListed(t *testing.T, dir, name string) {
	t.Helper()
	if _, ok := r.find(t, dir, name); ok {
		t.Fatalf("%s still listed in %s", name, dir)
	}
}

func (r *matrixRun) waitListed(t *testing.T, dir, name string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := r.find(t, dir, name); ok {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("%s never appeared in %s (async move)", name, dir)
}

func (r *matrixRun) assertFile(t *testing.T, path string, want []byte) {
	t.Helper()
	st, body, _ := r.get(t, "/api/local/file?"+r.q(path), nil)
	if st != http.StatusOK || !bytes.Equal(body, want) {
		t.Fatalf("GET file %s: status %d, %d bytes (want 200 and the %d plaintext bytes)", path, st, len(body), len(want))
	}
}

func (r *matrixRun) assertRange(t *testing.T, path string, from, to int) {
	t.Helper()
	hdr := http.Header{"Range": {fmt.Sprintf("bytes=%d-%d", from, to)}}
	st, body, _ := r.get(t, "/api/local/file?"+r.q(path), hdr)
	if st != http.StatusPartialContent || !bytes.Equal(body, r.content[from:to+1]) {
		t.Fatalf("Range %d-%d: status %d, %d bytes (want 206 and the plaintext slice)", from, to, st, len(body))
	}
}

// ─── disk assertions ───────────────────────────────────────────────────────

// assertDisk walks the mount's host directory. Plaintext: the token must show
// up (proves the walk sees what the API wrote). Encrypted: no file or directory
// name and no file content may contain it.
func (r *matrixRun) assertDisk(t *testing.T) {
	t.Helper()
	inNames, inContent := scanForToken(t, r.m.dir, r.token)
	if !r.m.encrypted {
		if !inNames || !inContent {
			t.Fatalf("plaintext fixture: token not found on disk under %s (names %v, content %v) — wrong E2E_PLAIN_MOUNT dir?", r.m.dir, inNames, inContent)
		}
		return
	}
	if inNames {
		t.Fatal("encrypted mount: a plaintext name is on disk")
	}
	if inContent {
		t.Fatal("encrypted mount: plaintext content is on disk")
	}
	if n := countFiles(t, r.m.dir); n == 0 {
		t.Fatalf("encrypted fixture: no files under %s — wrong E2E_ENCRYPTED_MOUNT dir?", r.m.dir)
	}
}

func scanForToken(t *testing.T, root, token string) (inNames, inContent bool) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(d.Name(), token) {
			inNames = true
		}
		if d.Type().IsRegular() && fileContains(p, token) {
			inContent = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return inNames, inContent
}

func fileContains(path, token string) bool {
	data, err := os.ReadFile(path) // #nosec G304 -- fixture dir of this test run
	return err == nil && bytes.Contains(data, []byte(token))
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
		}
		return nil
	})
	return n
}

// ─── transport + fixtures ──────────────────────────────────────────────────

func (r *matrixRun) get(t *testing.T, path string, hdr http.Header) (int, []byte, http.Header) {
	t.Helper()
	return r.send(t, "GET", path, "", nil, hdr)
}

// send is rawDo for binary bodies, custom content types and extra headers.
func (r *matrixRun) send(t *testing.T, method, path, ctype string, body io.Reader, hdr http.Header) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, env.baseURL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	req.Header.Set("Authorization", "Bearer "+app.token)
	resp, err := app.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("%s %s: read body: %v", method, path, err)
	}
	return resp.StatusCode, data, resp.Header
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for x := 0; x < 32; x++ {
		for y := 0; y < 32; y++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 8), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipWith(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err == nil {
		_, err = w.Write([]byte(content))
	}
	if err != nil || zw.Close() != nil {
		t.Fatalf("build zip: %v", err)
	}
	return buf.Bytes()
}
