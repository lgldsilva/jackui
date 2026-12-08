package publicationstream

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// ---- fixture: deterministic multi-file torrent with v1 piece hashes ----

type fixtureSpec struct {
	Path   string
	Length int64
}

type fixtureFile struct {
	fixtureSpec
	SHA256 string
}

type fixture struct {
	Metainfo []byte
	Name     string
	PieceLen int64
	Files    []fixtureFile
	Total    int64
	Root     string // <root>/<Name>: the directory the torrent's info.Name maps to
}

// block derives deterministic content: sha256(seed || fileIndex || blockIndex).
func block(fileIndex, blockIndex int) []byte {
	var buf [20]byte
	binary.BigEndian.PutUint32(buf[0:4], uint32(fileIndex))
	binary.BigEndian.PutUint64(buf[4:12], uint64(blockIndex))
	s := sha256.Sum256(buf[:12])
	return s[:]
}

func buildFixture(t *testing.T, root, name string, pieceLen int64, specs []fixtureSpec) *fixture {
	t.Helper()
	dataRoot := filepath.Join(root, name)
	info := metainfo.Info{Name: name, PieceLength: pieceLen, Private: func() *bool { b := true; return &b }()}
	fx := &fixture{Name: name, PieceLen: pieceLen, Root: dataRoot}
	for i, spec := range specs {
		abs := filepath.Join(dataRoot, filepath.FromSlash(spec.Path))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		for remaining, bi := spec.Length, 0; remaining > 0; bi++ {
			b := block(i, bi)
			if int64(len(b)) > remaining {
				b = b[:remaining]
			}
			if _, err := f.Write(b); err != nil {
				t.Fatal(err)
			}
			h.Write(b)
			remaining -= int64(len(b))
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		info.Files = append(info.Files, metainfo.FileInfo{Length: spec.Length, Path: strings.Split(spec.Path, "/")})
		fx.Files = append(fx.Files, fixtureFile{fixtureSpec: spec, SHA256: hex.EncodeToString(h.Sum(nil))})
		fx.Total += spec.Length
	}
	// Piece hashes over the concatenated byte stream (what the seeder
	// serves), computed by metainfo itself (v1 piece hashing).
	if err := info.GeneratePieces(func(fi metainfo.FileInfo) (io.ReadCloser, error) {
		return os.Open(filepath.Join(dataRoot, filepath.Join(fi.Path...)))
	}); err != nil {
		t.Fatal(err)
	}
	infoBytes, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := (&metainfo.MetaInfo{InfoBytes: infoBytes}).Write(&out); err != nil {
		t.Fatal(err)
	}
	fx.Metainfo = out.Bytes()
	return fx
}

// ---- loopback seeder (no trackers, DHT, PEX, LSD, webseeds, uTP) ----

func loopbackClientConfig() *torrent.ClientConfig {
	cfg := torrent.NewDefaultClientConfig()
	cfg.DisableTrackers = true
	cfg.NoDHT = true
	cfg.DisableWebseeds = true
	cfg.DisableWebtorrent = true
	cfg.DisablePEX = true
	cfg.DisableIPv6 = true
	cfg.DisableUTP = true
	cfg.NoDefaultPortForwarding = true
	cfg.LocalServiceDiscovery = nil
	cfg.SetListenAddr("127.0.0.1:0")
	return cfg
}

type seeder struct {
	cl   *torrent.Client
	addr string
	once sync.Once
}

func startSeeder(t *testing.T, fx *fixture) *seeder {
	t.Helper()
	mi, err := metainfo.Load(bytes.NewReader(fx.Metainfo))
	if err != nil {
		t.Fatal(err)
	}
	cfg := loopbackClientConfig()
	cfg.Seed = true
	// storage.NewFile resolves files as <baseDir>/<info.Name>/..., and fx.Root
	// already is <info.Name>: its parent is the base directory. The seeder is
	// the remote peer of the fixture: its piece-completion journal stays in
	// memory so nothing but the fixture content lands on disk.
	cfg.DefaultStorage = storage.NewFileWithCompletion(filepath.Dir(fx.Root), storage.NewMapPieceCompletion())
	cl, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := cl.AddTorrent(mi)
	if err != nil {
		cl.Close()
		t.Fatal(err)
	}
	<-tr.GotInfo()
	if err := tr.VerifyData(); err != nil {
		cl.Close()
		t.Fatalf("verifying seeder data: %v", err)
	}
	// VerifyData only reports context/closure errors, never a failed hash: a
	// wrong storage base directory would yield a seeder with zero bytes.
	if got := tr.BytesCompleted(); got != tr.Length() {
		cl.Close()
		t.Fatalf("seeder verified %d of %d bytes", got, tr.Length())
	}
	s := &seeder{cl: cl}
	for _, a := range cl.ListenAddrs() {
		if ta, ok := a.(*net.TCPAddr); ok && ta.IP.IsLoopback() {
			s.addr = ta.String()
		}
	}
	if s.addr == "" {
		cl.Close()
		t.Fatal("seeder has no loopback TCP address")
	}
	t.Cleanup(s.stop)
	return s
}

// stop closes the seeder's client (simulates the peer going away).
func (s *seeder) stop() { s.once.Do(func() { _ = errors.Join(s.cl.Close()...) }) }

// ---- simulated Drive receiver (resumable sessions), loopback only ----

// fakeRevision is one immutable revision of a Drive file. Revisions are
// stored separately from the file's current head and retention (keepForever)
// is per revision, like Drive: a test can swap the head, or read an older
// revision back, and assert exactly which revision was pinned.
type fakeRevision struct {
	id   string
	data []byte
}

type fakeObject struct {
	id, name string
	head     string
	order    []string // revisions in creation order
	byRev    map[string]*fakeRevision
}

func (o *fakeObject) revision(id string) *fakeRevision { return o.byRev[id] }
func (o *fakeObject) bytes() []byte                    { return o.byRev[o.head].data }
func (o *fakeObject) addRevision(id string, data []byte, makeHead bool) {
	o.byRev[id] = &fakeRevision{id: id, data: append([]byte(nil), data...)}
	o.order = append(o.order, id)
	if makeHead {
		o.head = id
	}
}

type fakeSession struct {
	id string
	// fileID is the file the session writes (== id for a create session);
	// update marks a resumable UPDATE session, whose completion adds a new
	// head revision to the existing object instead of creating it.
	fileID   string
	update   bool
	name     string
	total    int64
	received int64
	buf      bytes.Buffer
	expired  bool
	// completedRev is the revision Drive created when this session finished
	// ("" while live). Drive keeps answering the session's status probe with
	// 200/201 (the completed file resource, at its CURRENT head) for a while,
	// which is how a lost final acknowledgement is discovered on the next
	// attempt.
	completedRev string
}

type fakeDrive struct {
	t       *testing.T
	account string
	srv     *httptest.Server

	mu        sync.Mutex
	nextID    int
	objects   map[string]*fakeObject
	sessions  map[string]*fakeSession
	byName    map[string]*fakeObject // completed object per operation key (name)
	keep      map[string]bool        // pinned revisions, keyed "<file id>/<revision id>"
	patches   int                    // keepForever PATCHes received
	metaGets  int                    // GET /files/<id> answered (before faults)
	initiated int
	probes    int
	dataPuts  int
	notFound  int
	expired   int
	bodyBytes int64 // request body bytes consumed across all data PUTs
	// expireAt lists cumulative received-byte thresholds (per session) at
	// which the session is dropped. The in-flight PUT is drained and then
	// answered 404, like a receiver that only learns of the expiry at the
	// end of the request. Each threshold is consumed once, in order.
	expireAt []int64
	// permanent404 answers 404 to every session PUT, even for new sessions.
	permanent404 bool
	// loseFinalACK completes the object when a data PUT ends and then aborts
	// the connection WITHOUT a response: the uploader sees a transport error
	// although the receiver holds the complete object (the lost final
	// acknowledgement). The completed session is kept, so a later status probe
	// answers 200 with the file resource instead of 308.
	loseFinalACK bool
	// omitRevision makes every completed-session answer omit headRevisionId:
	// the object exists but the receiver gives no evidence of its revision.
	omitRevision bool
	lostAcks     int
	updates      int // resumable UPDATE sessions initiated
	updatePuts   int // UPDATE sessions completed
	// onProbe, when set, runs after a status probe is counted and before it
	// is answered: a barrier the test uses to change the world (revoke
	// authorization, swap the head) while the uploader waits on the probe.
	onProbe func()
	// faults are one-shot failures injected before the handler runs:
	// metadata404/503 make the next GET /files/<id> answer 404/503 and
	// revision503 the next GET /files/<id>/revisions/<rev>; each is consumed
	// once, in order, and counts down.
	metadata404, metadata503, revision503 int
	// afterBytes, when set, is called with the cumulative bytes a data PUT has
	// consumed so far, on every chunk, until it returns true (used to
	// withdraw the seeder mid-upload at a known offset).
	afterBytes func(n int64) bool
}

// memoryState mirrors SQLStateStore: the journal is keyed by
// (account, destination, idempotency key) and an unknown key is an empty
// state, never another intent's session.
type memoryState struct {
	mu           sync.Mutex
	states       map[string]publicationdrive.UploadState
	destinations map[string]string
}

func stateKey(account, destination, key string) string {
	return account + "\x00" + destination + "\x00" + key
}

func (m *memoryState) Load(_ context.Context, account, destination, key string) (publicationdrive.UploadState, error) {
	if account == "" || destination == "" || key == "" {
		return publicationdrive.UploadState{}, publicationdrive.ErrState
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.states[stateKey(account, destination, key)], nil
}
func (m *memoryState) Save(_ context.Context, account, destination, key string, s publicationdrive.UploadState) error {
	if account == "" || destination == "" || key == "" {
		return publicationdrive.ErrState
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.states == nil {
		m.states = map[string]publicationdrive.UploadState{}
	}
	m.states[stateKey(account, destination, key)] = s
	if m.destinations == nil {
		m.destinations = map[string]string{}
	}
	m.destinations[account+"\x00"+s.FileID] = destination
	return nil
}
func (m *memoryState) DestinationForFile(_ context.Context, account, fileID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.destinations[account+"\x00"+fileID]
	if !ok {
		return "", publicationdrive.ErrState
	}
	return d, nil
}

type fixtureGuard struct{}

func (fixtureGuard) ResolveDriveDestination(_ context.Context, account, logical string) (publicationdrive.DriveDestination, error) {
	if account == "" || logical == "" {
		return publicationdrive.DriveDestination{}, publicationdrive.ErrUnsupported
	}
	return publicationdrive.DriveDestination{FolderID: "folder-id"}, nil
}

func startFakeDrive(t *testing.T, account string) *fakeDrive {
	t.Helper()
	d := &fakeDrive{t: t, account: account, objects: map[string]*fakeObject{}, sessions: map[string]*fakeSession{}, byName: map[string]*fakeObject{}, keep: map[string]bool{}}
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *fakeDrive) provider(state publicationdrive.StateStore, idle time.Duration) *publicationdrive.Provider {
	return &publicationdrive.Provider{Client: d.srv.Client(), BaseURL: d.srv.URL, UploadURL: d.srv.URL + "/upload", Token: "fixture-token", State: state,
		AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureGuard{}, StreamIdleTimeout: idle}
}

func (d *fakeDrive) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (d *fakeDrive) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer fixture-token" {
		d.t.Errorf("missing bearer token on %s", r.URL.Path)
	}
	switch {
	case r.URL.Path == "/about":
		d.writeJSON(w, map[string]any{"user": map[string]string{"emailAddress": d.account}})
	case r.URL.Path == "/files/generateIds":
		d.mu.Lock()
		d.nextID++
		id := fmt.Sprintf("file-%d", d.nextID)
		d.mu.Unlock()
		d.writeJSON(w, map[string]any{"ids": []string{id}})
	case r.URL.Path == "/upload/files" && r.Method == http.MethodPost:
		var meta struct {
			ID      string   `json:"id"`
			Name    string   `json:"name"`
			Parents []string `json:"parents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&meta); err != nil {
			d.t.Errorf("initiation metadata: %v", err)
		}
		if len(meta.Parents) != 1 || meta.Parents[0] != "folder-id" {
			d.t.Errorf("initiation parents=%v", meta.Parents)
		}
		var total int64
		if _, err := fmt.Sscanf(r.Header.Get("X-Upload-Content-Length"), "%d", &total); err != nil {
			d.t.Errorf("X-Upload-Content-Length=%q", r.Header.Get("X-Upload-Content-Length"))
		}
		d.mu.Lock()
		if o := d.objects[meta.ID]; o != nil {
			lost := d.loseFinalACK || d.lostAcks > 0
			d.mu.Unlock()
			// After a lost final acknowledgement a re-initiation (session gone,
			// object kept) is the scenario under test, not a fixture mistake.
			if !lost {
				d.t.Errorf("initiation for %s, an object the receiver already completed", meta.ID)
			}
			http.Error(w, "file id already used", http.StatusConflict)
			return
		}
		d.initiated++
		sess := &fakeSession{id: meta.ID, fileID: meta.ID, name: meta.Name, total: total}
		d.sessions[meta.ID] = sess
		d.mu.Unlock()
		w.Header().Set("Location", d.srv.URL+"/session/"+sess.id)
		w.WriteHeader(http.StatusOK)
	case strings.HasPrefix(r.URL.Path, "/upload/files/") && r.Method == http.MethodPatch:
		d.initiateUpdate(w, r)
	case strings.HasPrefix(r.URL.Path, "/session/") && r.Method == http.MethodPut:
		d.putSession(w, r)
	// Metadata is exactly GET /files/<id>; revision paths
	// (/files/<id>/revisions/<rev>) are matched by the cases below.
	case strings.HasPrefix(r.URL.Path, "/files/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/files/"), "/") && r.Method == http.MethodGet && r.URL.Query().Get("alt") == "":
		id := strings.TrimPrefix(r.URL.Path, "/files/")
		d.mu.Lock()
		o := d.objects[id]
		d.metaGets++
		fault := 0
		if d.metadata404 > 0 {
			d.metadata404, fault = d.metadata404-1, 404
		} else if d.metadata503 > 0 {
			d.metadata503, fault = d.metadata503-1, 503
		}
		d.mu.Unlock()
		if fault != 0 {
			http.Error(w, "injected transient fault", fault)
			return
		}
		if o == nil {
			http.NotFound(w, r)
			return
		}
		d.writeJSON(w, map[string]any{"id": o.id, "size": fmt.Sprint(len(o.bytes())), "mimeType": "application/octet-stream", "headRevisionId": o.head, "parents": []string{"folder-id"}})
	case strings.Contains(r.URL.Path, "/revisions/") && r.Method == http.MethodGet && r.URL.Query().Get("alt") == "media":
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // files/<id>/revisions/<rev>
		d.mu.Lock()
		rev := d.revisionOf(parts[1], parts[3])
		d.mu.Unlock()
		if rev == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(rev.data)
	case strings.Contains(r.URL.Path, "/revisions/") && r.Method == http.MethodPatch:
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		d.mu.Lock()
		if d.revisionOf(parts[1], parts[3]) == nil {
			d.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		d.keep[parts[1]+"/"+parts[3]] = true
		d.patches++
		d.mu.Unlock()
		d.revisionJSON(w, r, parts[1], parts[3])
	case strings.Contains(r.URL.Path, "/revisions/") && r.Method == http.MethodGet:
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		d.revisionJSON(w, r, parts[1], parts[3])
	default:
		d.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}
}

// revisionOf resolves a revision of a file independently of its current head.
func (d *fakeDrive) revisionOf(id, rev string) *fakeRevision {
	if o := d.objects[id]; o != nil {
		return o.revision(rev)
	}
	return nil
}

func (d *fakeDrive) revisionJSON(w http.ResponseWriter, r *http.Request, id, rev string) {
	d.mu.Lock()
	got := d.revisionOf(id, rev)
	keep := d.keep[id+"/"+rev]
	var fault int
	if d.revision503 > 0 {
		d.revision503, fault = d.revision503-1, 503
	}
	d.mu.Unlock()
	if fault != 0 {
		http.Error(w, "injected transient fault", fault)
		return
	}
	if got == nil {
		http.NotFound(w, r)
		return
	}
	d.writeJSON(w, map[string]any{"id": rev, "size": fmt.Sprint(len(got.data)), "keepForever": keep})
}

// putSession implements the resumable PUT: a status probe ("bytes */total"),
// a data PUT, 404 for unknown/expired sessions, 308 with the committed Range
// and 200 with the final object metadata.
func (d *fakeDrive) putSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/session/")
	probe := strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */")
	d.mu.Lock()
	sess := d.sessions[id]
	permanent := d.permanent404
	if probe {
		d.probes++ // every status probe, whatever the answer will be
	}
	hook := d.onProbe
	d.mu.Unlock()
	if probe && hook != nil {
		hook()
	}
	if permanent || sess == nil {
		_, _ = io.Copy(io.Discard, r.Body)
		d.mu.Lock()
		d.notFound++
		d.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if completedRev := sess.completedRev; completedRev != "" {
		// Drive answers a completed session with the file resource, whatever the
		// PUT is; a data PUT's body is drained, never stored.
		if !probe {
			_, _ = io.Copy(io.Discard, r.Body)
		}
		d.completedJSON(w, d.objects[sess.fileID])
		return
	}
	if probe {
		d.mu.Lock()
		received, expired := sess.received, sess.expired
		d.mu.Unlock()
		if expired {
			d.mu.Lock()
			d.notFound++
			d.mu.Unlock()
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if received > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", received-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect) // 308
		return
	}
	// Data PUT: consume the body in bounded chunks so thresholds and hooks
	// fire at known offsets, then commit, expire or keep the partial session.
	d.mu.Lock()
	d.dataPuts++
	expired := sess.expired
	d.mu.Unlock()
	if expired {
		_, _ = io.Copy(io.Discard, r.Body)
		d.mu.Lock()
		d.notFound++
		d.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var expected int64
	if _, err := fmt.Sscanf(r.Header.Get("Content-Length"), "%d", &expected); err != nil {
		d.t.Errorf("data PUT Content-Length=%q", r.Header.Get("Content-Length"))
	}
	buf := make([]byte, 64<<10)
	expireNow := false
	var bodyErr error
	var got int64 // bytes of THIS request's body
	for {
		n, rerr := r.Body.Read(buf)
		if n > 0 {
			got += int64(n)
			d.mu.Lock()
			sess.received += int64(n)
			sess.buf.Write(buf[:n])
			d.bodyBytes += int64(n)
			received := sess.received
			hook := d.afterBytes
			if len(d.expireAt) > 0 && received >= d.expireAt[0] {
				d.expireAt = d.expireAt[1:]
				sess.expired = true
				d.expired++
				expireNow = true
			}
			d.mu.Unlock()
			if hook != nil && hook(received) {
				d.mu.Lock()
				d.afterBytes = nil
				d.mu.Unlock()
			}
			if expireNow {
				// The session is gone; the receiver only reports it after the
				// request ends, so drain (and count) the rest of the body.
				dn, _ := io.Copy(io.Discard, r.Body)
				d.mu.Lock()
				d.bodyBytes += dn
				d.mu.Unlock()
				break
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				bodyErr = rerr
			}
			break
		}
	}
	d.mu.Lock()
	expired = sess.expired
	received := sess.received
	d.mu.Unlock()
	if expired {
		d.mu.Lock()
		d.notFound++
		d.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if bodyErr != nil && got < expected {
		// The client's body stopped before the declared length (its source
		// failed). Like a resumable session, what arrived stays committed to the
		// live session and no object is created: answer Resume Incomplete.
		d.t.Logf("incomplete data PUT on %s: %d of %d bytes of this request (%v); session stays live with %d bytes", id, got, expected, bodyErr, received)
		if received > 0 {
			w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", received-1))
		}
		w.WriteHeader(http.StatusPermanentRedirect) // 308 Resume Incomplete
		return
	}
	d.mu.Lock()
	data := append([]byte(nil), sess.buf.Bytes()...)
	if int64(len(data)) != sess.total {
		d.mu.Unlock()
		d.t.Errorf("completed session %s has %d bytes, want %d", id, len(data), sess.total)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	d.nextID++
	rev := fmt.Sprintf("revision-%d", d.nextID)
	o := d.objects[sess.fileID]
	if sess.update {
		o.addRevision(rev, data, true)
		d.updatePuts++
	} else {
		o = &fakeObject{id: id, name: sess.name, byRev: map[string]*fakeRevision{}}
		o.addRevision(rev, data, true)
		d.objects[id] = o
		d.byName[sess.name] = o
	}
	sess.completedRev = rev
	lost := d.loseFinalACK
	if lost { // one-shot: the next completion answers
		d.lostAcks++
		d.loseFinalACK = false
	}
	d.mu.Unlock()
	if lost {
		// The object is complete on the receiver; the response never reaches
		// the uploader.
		panic(http.ErrAbortHandler)
	}
	d.completedJSON(w, o)
}

// initiateUpdate opens a resumable UPDATE session on an existing file: its
// completion adds a new head revision (see putSession).
func (d *fakeDrive) initiateUpdate(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/upload/files/")
	_, _ = io.Copy(io.Discard, r.Body)
	var total int64
	if _, err := fmt.Sscanf(r.Header.Get("X-Upload-Content-Length"), "%d", &total); err != nil || r.URL.Query().Get("uploadType") != "resumable" {
		d.t.Errorf("update initiation length=%q uploadType=%q", r.Header.Get("X-Upload-Content-Length"), r.URL.Query().Get("uploadType"))
	}
	d.mu.Lock()
	o := d.objects[id]
	if o == nil {
		d.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	d.updates++
	sess := &fakeSession{id: fmt.Sprintf("%s-update-%d", id, d.updates), fileID: id, update: true, name: o.name, total: total}
	d.sessions[sess.id] = sess
	d.mu.Unlock()
	w.Header().Set("Location", d.srv.URL+"/session/"+sess.id)
	w.WriteHeader(http.StatusOK)
}

// updateCounters reports the UPDATE sessions initiated and completed.
func (d *fakeDrive) updateCounters() (initiated, completed int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.updates, d.updatePuts
}

// completedJSON is the 200 body of a finished resumable session.
func (d *fakeDrive) completedJSON(w http.ResponseWriter, o *fakeObject) {
	d.mu.Lock()
	omit := d.omitRevision
	d.mu.Unlock()
	resource := map[string]any{"id": o.id, "size": fmt.Sprint(len(o.bytes())), "mimeType": "application/octet-stream"}
	if !omit {
		resource["headRevisionId"] = o.head // the CURRENT head, like Drive's file resource
	}
	d.writeJSON(w, resource)
}

// swapHead writes a NEW revision with `data` and makes it the file's head: a
// remote write to the same file id between the uploader's attempts. Every
// earlier revision stays readable by its own id.
func (d *fakeDrive) swapHead(key string, data []byte) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	o := d.byName[key]
	d.nextID++
	rev := fmt.Sprintf("revision-%d", d.nextID)
	o.addRevision(rev, data, true)
	return rev
}

// setFaults arms one-shot failures (see the fields).
func (d *fakeDrive) setFaults(metadata404, metadata503, revision503 int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.metadata404, d.metadata503, d.revision503 = metadata404, metadata503, revision503
}

// setOnProbe installs the status-probe barrier (see onProbe).
func (d *fakeDrive) setOnProbe(hook func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onProbe = hook
}

// pinned reports the revisions that received a keepForever PATCH, as
// "<file id>/<revision id>".
func (d *fakeDrive) pinned() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := []string{}
	for k := range d.keep {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// dropSession models the resumable session expiring on the receiver.
func (d *fakeDrive) dropSession(key string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.sessions, d.byName[key].id)
}

func (d *fakeDrive) setOmitRevision(v bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.omitRevision = v
}

func (d *fakeDrive) object(key string) *fakeObject {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.byName[key]
}

func (d *fakeDrive) counters() (initiated, probes, dataPuts, notFound, expired int, bodyBytes int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.initiated, d.probes, d.dataPuts, d.notFound, d.expired, d.bodyBytes
}

func (d *fakeDrive) lostACKs() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lostAcks
}

// ---- test harness ----

const (
	miB        = 1 << 20
	pieceLen   = 256 << 10
	cacheCap   = 8 * miB
	driveAcct  = "drive-fixture@example.invalid"
	stallIn    = 700 * time.Millisecond
	idleStream = 30 * time.Second
)

type harness struct {
	fx     *fixture
	seed   *seeder
	drive  *fakeDrive
	state  *memoryState
	tmp    string
	opened int
}

// realTempDir is t.TempDir() with symbolic links resolved. New refuses a
// CacheDir reached through a link (rejectLinks), and on some hosts the
// system temporary path itself is one (macOS /var → /private/var): the tests
// must hand New the real path, so what they exercise is the rule, not the host.
func realTempDir(t *testing.T) string {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return tmp
}

func newHarness(t *testing.T, specs []fixtureSpec) *harness {
	t.Helper()
	tmp := realTempDir(t)
	fx := buildFixture(t, tmp, "pubstream-fixture", pieceLen, specs)
	h := &harness{fx: fx, tmp: tmp, state: &memoryState{}}
	h.drive = startFakeDrive(t, driveAcct)
	return h
}

// source opens a Source over a private cache directory bound to addr.
func (h *harness) source(t *testing.T, addr string, mutate func(*Config)) *Source {
	t.Helper()
	cfg := Config{Metainfo: h.fx.Metainfo, CacheDir: filepath.Join(h.tmp, "cache"), Capacity: cacheCap, Peers: []string{addr}, StallTimeout: stallIn}
	if mutate != nil {
		mutate(&cfg)
	}
	s, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// boundStager is a Stager together with the manifest digest of its file.
type boundStager struct {
	*Stager
	digest string
	opened int
}

func (b *boundStager) OpenBody(ctx context.Context, node, path, asset, version string) (publicationintent.StreamingBody, error) {
	b.opened++
	return b.Stager.OpenBody(ctx, node, path, asset, version)
}

func (h *harness) stager(s *Source, index int) *boundStager {
	f := h.fx.Files[index]
	st := &Stager{Source: s, FileIndex: index, Size: f.Length, NodeID: "node-edge", SourcePath: "/staging/" + h.fx.Name, AssetID: h.fx.Name + "/" + f.Path, AssetVersion: s.InfoHash().String()}
	return &boundStager{Stager: st, digest: f.SHA256}
}

func streamRequest(st *boundStager, key string) publicationintent.StreamRequest {
	return publicationintent.StreamRequest{NodeID: st.NodeID, SourcePath: st.SourcePath, AssetID: st.AssetID, AssetVersion: st.AssetVersion,
		AccountID: driveAcct, DestinationID: "folder-id", Key: key, Size: st.Size, Digest: st.digest}
}

// verifyRemote reads the exact pinned revision back from the receiver and
// compares the full content digest (independent of the uploader's own claim).
func verifyRemote(t *testing.T, p *publicationdrive.Provider, remote publicationintent.RemoteObject, size int64, digest string) {
	t.Helper()
	got, err := publicationverify.Verify(context.Background(), p, publicationverify.Expectation{AccountID: remote.AccountID, ObjectID: remote.ObjectID, Version: remote.Version, Size: size, SHA256: digest})
	if err != nil || got.SHA256 != digest || got.Size != size {
		t.Fatalf("independent remote verification failed: got=%+v err=%v", got, err)
	}
}

// sampleCache polls the source until stop is closed and returns the peaks.
type cachePeaks struct {
	filled, dir int64
}

func sampleCache(s *Source, stop <-chan struct{}) chan cachePeaks {
	out := make(chan cachePeaks, 1)
	go func() {
		var pk cachePeaks
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				st := s.Stats()
				pk.filled, pk.dir = max(pk.filled, st.CacheFilled), max(pk.dir, st.CacheDirBytes)
				out <- pk
				return
			case <-tick.C:
				st := s.Stats()
				pk.filled, pk.dir = max(pk.filled, st.CacheFilled), max(pk.dir, st.CacheDirBytes)
			}
		}
	}()
	return out
}
