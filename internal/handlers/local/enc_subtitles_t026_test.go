package local

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	lb "github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/subtitles"
)

// T026: probe, sidecar listing/read, auto subtitles and the auto-fetch status
// on an encrypted mount resolve through the crypto layer. Before, each of them
// stat-ed the plaintext name, which never exists on disk, and answered 404.

func encT026Router(b *lb.Browser) *gin.Engine {
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}))
	r.GET("/probe", LocalProbe(b))
	r.GET("/sidecars", LocalSidecars(b))
	r.GET("/sidecar", LocalSidecarRead(b))
	r.GET("/auto", LocalSubtitlesAuto(b, subtitles.New("", "", "", "")))
	return r
}

func encT026Files() map[string][]byte {
	return map[string][]byte{
		"movie.mkv":        bytes.Repeat([]byte{1}, 128<<10),
		"movie.pt-BR.srt":  []byte("1\n00:00:01,000 --> 00:00:02,000\nOlá\n"),
		"other.vtt":        []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nhi\n"),
		"movie.en.ass":     []byte("[Script Info]\n"),
		"notes.txt":        []byte("not a subtitle"),
		"tiny.mkv":         []byte("x"),
		"huge.srt":         make([]byte, maxSidecarBytes+1),
		"audio.wav":        wavBytes(),
		"movie.de.sub.srt": []byte("1\n00:00:01,000 --> 00:00:02,000\nHallo\n"),
	}
}

func TestEncryptedSidecarsListThroughTheNamespace(t *testing.T) {
	b, fsys, root := newEncMount(t, encT026Files())
	r := encT026Router(b)
	w := hgBGET(t, r, "/sidecars?mount=Media&path=movie.mkv")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	var subs []localSidecarSub
	if err := json.Unmarshal(w.Body.Bytes(), &subs); err != nil {
		t.Fatal(err)
	}
	names := map[string]int{}
	for _, s := range subs {
		names[s.Name] = s.Match
	}
	for _, want := range []string{"movie.pt-BR.srt", "other.vtt", "movie.en.ass", "huge.srt"} {
		if _, ok := names[want]; !ok {
			t.Errorf("sidecar %s missing from %v", want, names)
		}
	}
	if _, ok := names["notes.txt"]; ok {
		t.Error("a non-subtitle file was listed")
	}
	if subs[0].Match != 2 || names["other.vtt"] != 1 {
		t.Errorf("basename matches must rank first: %+v", subs)
	}
	assertNoDiskWrites(t, root)

	fsys.failList = true
	b.InvalidateAll()
	if w := hgBGET(t, r, "/sidecars?mount=Media&path=movie.mkv"); w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "crypto") {
		t.Fatalf("list failure = %d %q, want a generic 502", w.Code, w.Body.String())
	}
}

func TestEncryptedSidecarReadDecrypts(t *testing.T) {
	b, fsys, root := newEncMount(t, encT026Files())
	r := encT026Router(b)
	w := hgBGET(t, r, "/sidecar?mount=Media&path=movie.mkv&name=movie.pt-BR.srt")
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "WEBVTT") || !strings.Contains(w.Body.String(), "Olá") {
		t.Fatalf("srt → vtt = %d %q", w.Code, w.Body.String())
	}
	if w := hgBGET(t, r, "/sidecar?mount=Media&path=movie.mkv&name=movie.en.ass"); w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("ass = %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	for url, want := range map[string]int{
		"/sidecar?mount=Media&path=movie.mkv&name=gone.srt":   http.StatusNotFound,
		"/sidecar?mount=Media&path=movie.mkv&name=huge.srt":   http.StatusRequestEntityTooLarge,
		"/sidecar?mount=Media&path=movie.mkv&name=..%2Fx.srt": http.StatusBadRequest,
	} {
		if w := hgBGET(t, r, url); w.Code != want {
			t.Errorf("%s = %d, want %d (%s)", url, w.Code, want, w.Body.String())
		}
	}
	fsys.failOpen = true
	if w := hgBGET(t, r, "/sidecar?mount=Media&path=movie.mkv&name=other.vtt"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "crypto") {
		t.Fatalf("open failure = %d %q, want a generic 500", w.Code, w.Body.String())
	}
	assertNoDiskWrites(t, root)
}

func TestEncryptedProbeUsesTheDecryptedView(t *testing.T) {
	b, fsys, root := newEncMount(t, encT026Files())
	r := encT026Router(b)
	if w := hgBGET(t, r, "/probe?mount=Media&path=gone.mkv"); w.Code != http.StatusNotFound {
		t.Fatalf("missing = %d, want 404", w.Code)
	}
	if hasBinary("ffprobe") {
		w := hgBGET(t, r, "/probe?mount=Media&path=audio.wav")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "pcm_s16le") {
			t.Fatalf("probe = %d %q", w.Code, w.Body.String())
		}
		before := fsys.openCount()
		if w := hgBGET(t, r, "/probe?mount=Media&path=audio.wav"); w.Code != http.StatusOK {
			t.Fatalf("cached probe = %d", w.Code)
		}
		if fsys.openCount() != before+1 { // existence check only, no second ffprobe read
			t.Errorf("cached probe opened %d times", fsys.openCount()-before)
		}
	}
	fsys.failOpen = true
	if w := hgBGET(t, r, "/probe?mount=Media&path=audio.wav"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "crypto") {
		t.Fatalf("open failure = %d %q, want a generic 500", w.Code, w.Body.String())
	}
	assertNoDiskWrites(t, root)
}

func TestEncryptedAutoSubtitlesHashTheMedia(t *testing.T) {
	b, fsys, _ := newEncMount(t, encT026Files())
	r := encT026Router(b)
	// The disabled client fails the search (502) only after the file was found
	// and hashed through the decrypted view; a missing file stays 404.
	for url, want := range map[string]int{
		"/auto?mount=Media&path=movie.mkv": http.StatusBadGateway,
		"/auto?mount=Media&path=tiny.mkv":  http.StatusBadGateway,
		"/auto?mount=Media&path=gone.mkv":  http.StatusNotFound,
	} {
		if w := hgBGET(t, r, url); w.Code != want {
			t.Errorf("%s = %d, want %d (%s)", url, w.Code, want, w.Body.String())
		}
	}
	fsys.failOpen = true
	if w := hgBGET(t, r, "/auto?mount=Media&path=movie.mkv"); w.Code != http.StatusInternalServerError {
		t.Fatalf("open failure = %d, want 500", w.Code)
	}
}

// openerFetcher implements the opener entry point and records what it reads.
type openerFetcher struct {
	fakeLocalFetcher
	mu   sync.Mutex
	from []string
	read [][]byte
}

func (f *openerFetcher) StartLocalFrom(hashKey string, fileIdx int, name string, open subtitles.LocalOpener) {
	rc, _, err := open()
	var data []byte
	if err == nil {
		data, _ = io.ReadAll(rc)
		_ = rc.Close()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.from = append(f.from, hashKey+"#"+strconvItoa(fileIdx)+"|"+name)
	f.read = append(f.read, data)
}

func encAutoStatusRouter(t *testing.T, b *lb.Browser, fetcher subtitleAutoFetcher) *gin.Engine {
	t.Helper()
	links, err := subtitles.NewLinksStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(withClaims(&auth.Claims{UserID: 1, Username: "alice", Role: auth.RoleUser}))
	r.GET("/api/local/subtitles/auto/:hash/:file", LocalSubtitlesAutoStatus(b, links, enabledClient(t), fetcher, autoCfg(true)))
	return r
}

func TestEncryptedAutoStatusHashesThroughTheOpener(t *testing.T) {
	files := encT026Files()
	b, _, root := newEncMount(t, files)
	fetcher := &openerFetcher{}
	r := encAutoStatusRouter(t, b, fetcher)

	w := getLocalAutoStatus(r, localInfoHash("Media", "movie.mkv"), "0")
	if w.Code != http.StatusOK || decodeLocalAutoStatus(t, w).Status != subtitles.StatusPending {
		t.Fatalf("status = %d %q, want pending", w.Code, w.Body.String())
	}
	if len(fetcher.from) != 1 || fetcher.from[0] != localInfoHash("Media", "movie.mkv")+"#0|movie.mkv" {
		t.Fatalf("StartLocalFrom = %v", fetcher.from)
	}
	if !bytes.Equal(fetcher.read[0], files["movie.mkv"]) {
		t.Fatal("the opener did not hand the decrypted media")
	}
	if fetcher.startCalls() != 0 {
		t.Fatal("the path-based StartLocal ran for an encrypted file")
	}
	if w := getLocalAutoStatus(r, localInfoHash("Media", "gone.mkv"), "0"); w.Code != http.StatusNotFound {
		t.Fatalf("missing = %d, want 404", w.Code)
	}
	assertNoDiskWrites(t, root)

	// A fetcher without the opener entry point cannot hash an encrypted file:
	// the route answers none instead of a pending that never resolves.
	plainOnly := &fakeLocalFetcher{}
	r = encAutoStatusRouter(t, b, plainOnly)
	w = getLocalAutoStatus(r, localInfoHash("Media", "movie.mkv"), "0")
	if w.Code != http.StatusOK || decodeLocalAutoStatus(t, w).Status != subtitleStatusNone || plainOnly.startCalls() != 0 {
		t.Fatalf("plain-only fetcher = %d %q (%d starts)", w.Code, w.Body.String(), plainOnly.startCalls())
	}
}

func TestStartLocalAutoFetchRoutesByMount(t *testing.T) {
	b, _, _ := newEncMount(t, encT026Files())
	f := &openerFetcher{}
	if !startLocalAutoFetch(f, b, "Plain", "x.mkv", "alice", "/abs/x.mkv") || f.startCalls() != 1 || len(f.from) != 0 {
		t.Fatalf("plaintext mount must use the path entry point (%d, %v)", f.startCalls(), f.from)
	}
	if !startLocalAutoFetch(f, b, "Media", "movie.mkv", "alice", "") || len(f.from) != 1 {
		t.Fatalf("encrypted mount must use the opener (%v)", f.from)
	}
	if startLocalAutoFetch(&fakeLocalFetcher{}, b, "Media", "movie.mkv", "alice", "") {
		t.Fatal("a fetcher without the opener reported a started fetch")
	}
}
