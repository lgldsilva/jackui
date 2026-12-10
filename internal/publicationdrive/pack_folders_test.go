package publicationdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

const packAccount = "drive-fixture@example.invalid"

// packState is memoryState plus the pack-folder journal (PackFolderStore).
type packState struct {
	memoryState
	mu      sync.Mutex
	folders map[string]PackFolder // by root + "\x00" + path
	saveErr error
}

func folderKey(root, path string) string { return root + "\x00" + path }

// at returns the folder journaled for path under the fixture root.
func (s *packState) at(path string) PackFolder {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.folders[folderKey("folder-id", path)]
}

// put journals f under the fixture root.
func (s *packState) put(f PackFolder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Root == "" {
		f.Root = "folder-id"
	}
	s.folders[folderKey(f.Root, f.Path)] = f
}

func newPackState() *packState { return &packState{folders: map[string]PackFolder{}} }

func (s *packState) PackFolder(_ context.Context, _, _, root, path string) (PackFolder, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folders[folderKey(root, path)]
	return f, ok, nil
}

func (s *packState) PackFolderByID(_ context.Context, _, _, id string) (PackFolder, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.folders {
		if f.FolderID == id {
			return f, true, nil
		}
	}
	return PackFolder{}, false, nil
}

func (s *packState) SavePackFolder(_ context.Context, _, _ string, f PackFolder) (PackFolder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saveErr != nil {
		return PackFolder{}, s.saveErr
	}
	if got, ok := s.folders[folderKey(f.Root, f.Path)]; ok {
		return got, nil
	}
	s.folders[folderKey(f.Root, f.Path)] = f
	return f, nil
}

func (s *packState) ReplacePackFolder(_ context.Context, _, _ string, old, next PackFolder) (PackFolder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := folderKey(next.Root, next.Path)
	if s.folders[k].FolderID == old.FolderID {
		s.folders[k] = next
	}
	return s.folders[k], nil
}

func (s *packState) FileFolder(context.Context, string, string) (string, error) {
	if s.state.FolderID == "" {
		return "", ErrState
	}
	return s.state.FolderID, nil
}

// packDrive is a stateful Drive stand-in: folders and files by id, the
// resumable create, revisions and media for the files it stored.
type packDrive struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	objects map[string]fileMeta
	content map[string][]byte
	pending map[string]fileMeta // session -> object being uploaded
	nextID  int
	creates []string // folder creates, in order (name@parent)
	// conflictOnCreate answers the next folder create with 409 after
	// storing the folder (a concurrent create won).
	conflictOnCreate bool
	// fail answers "METHOD path" with the status instead of serving it.
	fail map[string]int
	// badCreate answers a folder create with another id.
	badCreate bool
}

func newPackDrive(t *testing.T) *packDrive {
	d := &packDrive{t: t, objects: map[string]fileMeta{"folder-id": {ID: "folder-id", MimeType: folderMimeType}},
		content: map[string][]byte{}, pending: map[string]fileMeta{}}
	d.srv = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.srv.Close)
	return d
}

func (d *packDrive) provider(state StateStore) *Provider {
	return &Provider{Client: d.srv.Client(), BaseURL: d.srv.URL, UploadURL: d.srv.URL + "/upload", Token: "fixture-token",
		State: state, AllowLoopbackHTTP: true, EnableWrites: true, DestinationGuard: fixtureDestinationGuard{}}
}

func (d *packDrive) serve(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := r.URL.Path
	if status, ok := d.fail[r.Method+" "+p]; ok {
		w.WriteHeader(status)
		return
	}
	switch {
	case p == "/about":
		_, _ = io.WriteString(w, `{"user":{"emailAddress":"`+packAccount+`"}}`)
	case p == "/files/generateIds":
		d.nextID++
		_, _ = fmt.Fprintf(w, `{"ids":["gen-%d"]}`, d.nextID)
	case p == "/files" && r.Method == http.MethodPost:
		d.createFolder(w, r)
	case p == "/upload/files" && r.Method == http.MethodPost:
		var m struct {
			ID      string   `json:"id"`
			Parents []string `json:"parents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		d.pending["/session/"+m.ID] = fileMeta{ID: m.ID, Parents: m.Parents, MimeType: "application/octet-stream"}
		w.Header().Set("Location", d.srv.URL+"/session/"+m.ID)
	case strings.HasPrefix(p, "/session/") && r.Method == http.MethodPut:
		d.finishUpload(w, r)
	case strings.HasPrefix(p, "/files/") && strings.Contains(p, "/revisions/"):
		d.revision(w, r)
	case strings.HasPrefix(p, "/files/") && r.Method == http.MethodGet:
		m, ok := d.objects[strings.TrimPrefix(p, "/files/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": m.ID, "size": fmt.Sprint(m.Size), "mimeType": m.MimeType,
			"headRevisionId": m.HeadRevisionID, "parents": m.Parents, "trashed": m.Trashed})
	default:
		http.NotFound(w, r)
	}
}

func (d *packDrive) createFolder(w http.ResponseWriter, r *http.Request) {
	var m struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Parents  []string `json:"parents"`
		MimeType string   `json:"mimeType"`
	}
	_ = json.NewDecoder(r.Body).Decode(&m)
	if m.MimeType != folderMimeType || len(m.Parents) != 1 || r.URL.Query().Get("supportsAllDrives") != "true" {
		d.t.Errorf("folder create %+v", m)
	}
	if _, exists := d.objects[m.ID]; exists {
		w.WriteHeader(http.StatusConflict)
		return
	}
	d.objects[m.ID] = fileMeta{ID: m.ID, MimeType: folderMimeType, Parents: m.Parents}
	d.creates = append(d.creates, m.Name+"@"+m.Parents[0])
	if d.badCreate {
		_, _ = io.WriteString(w, `{"id":"someone-else"}`)
		return
	}
	if d.conflictOnCreate {
		d.conflictOnCreate = false
		w.WriteHeader(http.StatusConflict)
		return
	}
	_, _ = fmt.Fprintf(w, `{"id":%q}`, m.ID)
}

func (d *packDrive) finishUpload(w http.ResponseWriter, r *http.Request) {
	m, ok := d.pending[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(r.Header.Get("Content-Range"), "bytes */") {
		w.WriteHeader(308)
		return
	}
	body, _ := io.ReadAll(r.Body)
	m.Size, m.HeadRevisionID = int64(len(body)), "rev-"+m.ID
	d.objects[m.ID], d.content[m.ID] = m, body
	_, _ = fmt.Fprintf(w, `{"id":%q,"size":"%d","headRevisionId":%q}`, m.ID, m.Size, m.HeadRevisionID)
}

func (d *packDrive) revision(w http.ResponseWriter, r *http.Request) {
	id := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/files/"), "/", 2)[0]
	m, ok := d.objects[id]
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.URL.Query().Get("alt") == "media" {
		_, _ = w.Write(d.content[id])
		return
	}
	_, _ = fmt.Fprintf(w, `{"id":%q,"size":"%d","keepForever":true}`, m.HeadRevisionID, m.Size)
}

func (d *packDrive) move(id, parent string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m := d.objects[id]
	m.Parents = []string{parent}
	d.objects[id] = m
}

func packUpload(t *testing.T, p *Provider, dir, key string, body []byte) (publicationintent.RemoteObject, error) {
	t.Helper()
	ctx := publicationintent.WithRemoteDir(publicationintent.WithDisplayName(context.Background(), "e01.mkv"), dir)
	return p.Upload(ctx, packAccount, "folder-id", key, int64(len(body)), bytes.NewReader(body))
}

func TestPackUploadCreatesFolderChainAndReadsBack(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	p := d.provider(state)
	body := []byte("pack episode bytes")
	remote, err := packUpload(t, p, "Pack/Season 1", "key-1", body)
	if err != nil {
		t.Fatal(err)
	}
	top, leaf := state.at("Pack"), state.at("Pack/Season 1")
	if top.ParentID != "folder-id" || leaf.ParentID != top.FolderID || state.state.FolderID != leaf.FolderID {
		t.Fatalf("journal top=%+v leaf=%+v state=%+v", top, leaf, state.state)
	}
	if got := d.objects[remote.ObjectID].Parents; len(got) != 1 || got[0] != leaf.FolderID {
		t.Fatalf("file parents = %v, want the leaf folder", got)
	}
	if want := []string{"Pack@folder-id", "Season 1@" + top.FolderID}; fmt.Sprint(d.creates) != fmt.Sprint(want) {
		t.Fatalf("creates = %v, want %v", d.creates, want)
	}
	// Readback proves the chain before reading the bytes.
	if _, err := p.Lookup(context.Background(), packAccount, remote.ObjectID); err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	rc, err := p.OpenVersion(context.Background(), packAccount, remote.ObjectID, remote.Version)
	if err != nil {
		t.Fatalf("OpenVersion: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, body) {
		t.Fatalf("read back %q", got)
	}
	if obj, found, err := p.LookupByIdempotencyKey(context.Background(), packAccount, "folder-id", "key-1"); err != nil || !found || obj.ObjectID != remote.ObjectID {
		t.Fatalf("LookupByIdempotencyKey = %+v %t %v", obj, found, err)
	}
	// Another file of the same pack reuses the folders.
	state.state = UploadState{}
	if _, err := packUpload(t, p, "Pack/Season 1", "key-2", []byte("second")); err != nil {
		t.Fatal(err)
	}
	if len(d.creates) != 2 {
		t.Fatalf("folders re-created: %v", d.creates)
	}
}

func TestPackFolderMovedOutFailsClosed(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	p := d.provider(state)
	remote, err := packUpload(t, p, "Pack/Extras", "key-1", []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	d.move(state.at("Pack").FolderID, "elsewhere")
	if _, err := p.Lookup(context.Background(), packAccount, remote.ObjectID); err == nil {
		t.Fatal("Lookup accepted a pack whose folder left the destination")
	}
	if _, err := p.OpenVersion(context.Background(), packAccount, remote.ObjectID, remote.Version); err == nil {
		t.Fatal("OpenVersion accepted a moved pack folder")
	}
	if _, _, err := p.LookupByIdempotencyKey(context.Background(), packAccount, "folder-id", "key-1"); err == nil {
		t.Fatal("LookupByIdempotencyKey accepted a moved pack folder")
	}
	// A NEW upload replaces the moved folder (and its child) with fresh
	// ones in the destination instead of failing forever.
	oldTop := state.at("Pack").FolderID
	state.state = UploadState{}
	if _, err := packUpload(t, p, "Pack/Extras", "key-2", []byte("y")); err != nil {
		t.Fatalf("new upload after the folder moved: %v", err)
	}
	top := state.at("Pack")
	if top.FolderID == oldTop || top.ParentID != "folder-id" || state.at("Pack/Extras").ParentID != top.FolderID || len(d.creates) != 4 {
		t.Fatalf("replacement journal top=%+v extras=%+v creates=%v", top, state.at("Pack/Extras"), d.creates)
	}
	// The file left in the moved folder still fails its readback.
	if _, err := p.Lookup(context.Background(), packAccount, remote.ObjectID); err == nil {
		t.Fatal("Lookup accepted a file of the replaced folder")
	}
}

func TestPackFolderTrashedIsReplacedForNewUploads(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	p := d.provider(state)
	if _, err := packUpload(t, p, "Pack", "key-1", []byte("x")); err != nil {
		t.Fatal(err)
	}
	old := state.at("Pack").FolderID
	d.mu.Lock()
	m := d.objects[old]
	m.Trashed = true
	d.objects[old] = m
	d.mu.Unlock()
	state.state = UploadState{}
	if _, err := packUpload(t, p, "Pack", "key-2", []byte("y")); err != nil {
		t.Fatalf("upload after the folder was trashed: %v", err)
	}
	if state.at("Pack").FolderID == old || state.state.FolderID != state.at("Pack").FolderID {
		t.Fatalf("trashed folder kept: journal=%+v state=%+v", state.at("Pack"), state.state)
	}
}

// A logical destination remapped to another folder starts a fresh chain;
// the old chain's journal neither blocks it nor proves anything under it.
func TestPackFolderChainIsPerDestinationRoot(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	if _, err := packUpload(t, d.provider(state), "Pack", "key-1", []byte("x")); err != nil {
		t.Fatal(err)
	}
	old := state.at("Pack")
	d.objects["new-root"] = fileMeta{ID: "new-root", MimeType: folderMimeType}
	p := d.provider(state)
	p.DestinationGuard = remappedGuard{}
	state.state = UploadState{}
	if _, err := packUpload(t, p, "Pack", "key-2", []byte("y")); err != nil {
		t.Fatalf("upload after the remap: %v", err)
	}
	state.mu.Lock()
	fresh := state.folders[folderKey("new-root", "Pack")]
	state.mu.Unlock()
	if fresh.FolderID == "" || fresh.FolderID == old.FolderID || fresh.ParentID != "new-root" {
		t.Fatalf("remapped chain = %+v (old %+v)", fresh, old)
	}
	c, base, _, _ := p.config()
	if _, _, err := p.verifyPackFolder(context.Background(), c, base, packAccount, "folder-id", DriveDestination{FolderID: "new-root"}, old.FolderID); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("old chain proved under the new root: %v", err)
	}
}

type remappedGuard struct{}

func (remappedGuard) ResolveDriveDestination(context.Context, string, string) (DriveDestination, error) {
	return DriveDestination{FolderID: "new-root"}, nil
}

func TestPackFolderJournaledButNotCreatedIsCreatedWithItsID(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	state.put(PackFolder{Path: "Pack", FolderID: "journaled-id", ParentID: "folder-id"})
	if _, err := packUpload(t, d.provider(state), "Pack", "key-1", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if m, ok := d.objects["journaled-id"]; !ok || m.MimeType != folderMimeType {
		t.Fatalf("journaled folder not created: %+v", d.objects)
	}
}

func TestPackFolderConcurrentCreateConverges(t *testing.T) {
	d := newPackDrive(t)
	d.conflictOnCreate = true
	state := newPackState()
	if _, err := packUpload(t, d.provider(state), "Pack", "key-1", []byte("x")); err != nil {
		t.Fatalf("409 on folder create must re-read and accept: %v", err)
	}
}

func TestPackFolderRefusals(t *testing.T) {
	d := newPackDrive(t)
	// A store without the folder journal cannot place a pack.
	if _, err := packUpload(t, d.provider(&memoryState{}), "Pack", "k", []byte("x")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("no PackFolderStore: %v", err)
	}
	// Invalid or too deep paths are refused before any create.
	deep := strings.TrimSuffix(strings.Repeat("d/", maxPackDepth+1), "/")
	for _, dir := range []string{"Pack/../x", deep} {
		if _, err := packUpload(t, d.provider(newPackState()), dir, "k", []byte("x")); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("dir %q: %v", dir, err)
		}
	}
	// A journaled parent other than the chain's (its parent was replaced)
	// is replaced by a fresh folder in the right parent.
	state := newPackState()
	state.put(PackFolder{Path: "Pack", FolderID: "a", ParentID: "other-root"})
	if _, err := packUpload(t, d.provider(state), "Pack", "k", []byte("x")); err != nil || state.at("Pack").ParentID != "folder-id" {
		t.Fatalf("misparented journal: %v %+v", err, state.at("Pack"))
	}
	// A replacement the journal refuses (another parent wins) fails closed.
	state = newPackState()
	state.put(PackFolder{Path: "Pack", FolderID: "a", ParentID: "other-root"})
	lying := &lyingReplace{packState: state}
	if _, err := packUpload(t, d.provider(lying), "Pack", "k", []byte("x")); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("replacement under another parent: %v", err)
	}
	// A journal write failure stops before the create.
	d = newPackDrive(t)
	state = newPackState()
	state.saveErr = errors.New("db down")
	if _, err := packUpload(t, d.provider(state), "Pack", "k", []byte("x")); err == nil || len(d.creates) != 0 {
		t.Fatalf("journal failure: err=%v creates=%v", err, d.creates)
	}
}

func TestPackSessionResumeChecksItsFolder(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	p := d.provider(state)
	if _, err := packUpload(t, p, "Pack/S1", "key-1", []byte("x")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	root := DriveDestination{FolderID: "folder-id"}
	c, base, _, _ := p.config()
	// The journaled session's folder must be the one the intent asks for.
	other := publicationintent.WithRemoteDir(ctx, "Pack")
	if _, err := p.bindPhysical(other, c, base, packAccount, "folder-id", root, state.state, true); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("folder/dir mismatch: %v", err)
	}
	// A root session asked for a pack dir is a changed destination too.
	rootState := UploadState{FileID: "f", FolderID: "folder-id"}
	if _, err := p.bindPhysical(other, c, base, packAccount, "folder-id", root, rootState, true); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("root session with dir: %v", err)
	}
	// A lookup never creates folders.
	if got, err := p.bindPhysical(publicationintent.WithRemoteDir(ctx, "New"), c, base, packAccount, "folder-id", root, UploadState{}, false); err != nil || got != root {
		t.Fatalf("read-only bind = %+v %v", got, err)
	}
	// Unknown folder ids, broken chains and a store without the journal
	// all fail closed.
	if _, _, err := p.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, "unknown"); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("unknown folder: %v", err)
	}
	leaf := state.at("Pack/S1")
	state.mu.Lock()
	delete(state.folders, folderKey("folder-id", "Pack/S1"))
	state.mu.Unlock()
	leaf.Path = "Other/S1"
	state.put(leaf)
	if _, _, err := p.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, leaf.FolderID); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("broken chain: %v", err)
	}
	plain := d.provider(&memoryState{})
	if _, _, err := plain.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, leaf.FolderID); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("no journal: %v", err)
	}
}

func TestPackStateRecognition(t *testing.T) {
	root := DriveDestination{FolderID: "folder-id"}
	p := &Provider{State: newPackState()}
	if !p.isPackState(UploadState{FolderID: "leaf"}, root) || p.isPackState(UploadState{FolderID: "folder-id"}, root) ||
		p.isPackState(UploadState{FolderID: "leaf", DriveID: "other"}, root) {
		t.Fatal("isPackState misclassifies")
	}
	if (&Provider{State: &memoryState{}}).isPackState(UploadState{FolderID: "leaf"}, root) {
		t.Fatal("a store without the folder journal has no pack states")
	}
	if packFolderAt(fileMeta{MimeType: "video/mp4", Parents: []string{"p"}}, "p", "") == nil ||
		packFolderAt(fileMeta{MimeType: folderMimeType, Parents: []string{"p"}, DriveID: "x"}, "p", "y") == nil ||
		packFolderAt(fileMeta{MimeType: folderMimeType, Parents: []string{"p"}}, "p", "") != nil {
		t.Fatal("packFolderAt")
	}
	if chainStep(PackFolder{Path: ""}, "") || !chainStep(PackFolder{Path: "a"}, "a/b") || chainStep(PackFolder{Path: "a"}, "c/b") {
		t.Fatal("chainStep")
	}
}

func TestPackFolderNetworkAndAuthorizationFailures(t *testing.T) {
	cases := map[string]func(d *packDrive, state *packState) context.Context{
		"generateIds fails": func(d *packDrive, _ *packState) context.Context {
			d.fail = map[string]int{"GET /files/generateIds": http.StatusInternalServerError}
			return context.Background()
		},
		"folder GET fails": func(d *packDrive, state *packState) context.Context {
			state.put(PackFolder{Path: "Pack", FolderID: "j", ParentID: "folder-id"})
			d.fail = map[string]int{"GET /files/j": http.StatusInternalServerError}
			return context.Background()
		},
		"folder create fails": func(d *packDrive, _ *packState) context.Context {
			d.fail = map[string]int{"POST /files": http.StatusForbidden}
			return context.Background()
		},
		"folder create answers another id": func(d *packDrive, _ *packState) context.Context {
			d.badCreate = true
			return context.Background()
		},
		"replacement id fails": func(d *packDrive, state *packState) context.Context {
			state.put(PackFolder{Path: "Pack", FolderID: "a", ParentID: "other-root"})
			d.fail = map[string]int{"GET /files/generateIds": http.StatusInternalServerError}
			return context.Background()
		},
		"revoked before the replacement": func(_ *packDrive, state *packState) context.Context {
			state.put(PackFolder{Path: "Pack", FolderID: "a", ParentID: "other-root"})
			return publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error { return errors.New("revoked") })
		},
		"revoked before the journal write": func(*packDrive, *packState) context.Context {
			return publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error { return errors.New("revoked") })
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			d := newPackDrive(t)
			state := newPackState()
			ctx := setup(d, state)
			ctx = publicationintent.WithRemoteDir(publicationintent.WithDisplayName(ctx, "e01.mkv"), "Pack")
			if _, err := d.provider(state).Upload(ctx, packAccount, "folder-id", "k", 1, bytes.NewReader([]byte("x"))); err == nil {
				t.Fatal("upload succeeded")
			}
			if state.state.FileID != "" {
				t.Fatalf("file journaled despite the folder failure: %+v", state.state)
			}
		})
	}
	// A revoked principal journals nothing and creates nothing.
	d := newPackDrive(t)
	state := newPackState()
	revoked := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error { return errors.New("revoked") })
	_, _ = d.provider(state).Upload(publicationintent.WithRemoteDir(revoked, "Pack"), packAccount, "folder-id", "k", 1, bytes.NewReader([]byte("x")))
	if len(state.folders) != 0 || len(d.creates) != 0 {
		t.Fatalf("revoked principal: folders=%v creates=%v", state.folders, d.creates)
	}
	// Journaled but missing, and the principal revoked before the create.
	state = newPackState()
	state.put(PackFolder{Path: "Pack", FolderID: "j", ParentID: "folder-id"})
	_, _ = d.provider(state).Upload(publicationintent.WithRemoteDir(revoked, "Pack"), packAccount, "folder-id", "k", 1, bytes.NewReader([]byte("x")))
	if len(d.creates) != 0 {
		t.Fatalf("created under a revoked principal: %v", d.creates)
	}
}

func TestVerifyPackFolderRefusesInconsistentJournal(t *testing.T) {
	d := newPackDrive(t)
	state := newPackState()
	p := d.provider(state)
	c, base, _, _ := p.config()
	root := DriveDestination{FolderID: "folder-id"}
	ctx := context.Background()
	// A top-level folder must have a one-component path.
	d.objects["top"] = fileMeta{ID: "top", MimeType: folderMimeType, Parents: []string{"folder-id"}}
	state.put(PackFolder{Path: "a/b", FolderID: "top", ParentID: "folder-id"})
	if _, _, err := p.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, "top"); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("top-level nested path: %v", err)
	}
	// A chain deeper than maxPackDepth is cut at the bound, even when
	// every link is consistent.
	state = newPackState()
	p = d.provider(state)
	parent, path := "folder-id", ""
	for i := 0; i <= maxPackDepth; i++ {
		id := fmt.Sprintf("deep-%d", i)
		path = strings.TrimPrefix(path+"/d", "/")
		d.objects[id] = fileMeta{ID: id, MimeType: folderMimeType, Parents: []string{parent}}
		state.put(PackFolder{Path: path, FolderID: id, ParentID: parent})
		parent = id
	}
	if _, _, err := p.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, parent); !errors.Is(err, ErrDestinationChanged) {
		t.Fatalf("over-deep chain: %v", err)
	}
	// One link shallower proves.
	if _, got, err := p.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, fmt.Sprintf("deep-%d", maxPackDepth-1)); err != nil || strings.Count(got, "/") != maxPackDepth-1 {
		t.Fatalf("deepest allowed chain: %q %v", got, err)
	}
	// A folder Drive no longer has fails the proof.
	state.put(PackFolder{Path: "gone", FolderID: "gone-id", ParentID: "folder-id"})
	if _, _, err := p.verifyPackFolder(ctx, c, base, packAccount, "folder-id", root, "gone-id"); err == nil {
		t.Fatal("missing folder accepted")
	}
}

// lyingReplace answers every replacement with a folder under another parent.
type lyingReplace struct{ *packState }

func (l *lyingReplace) ReplacePackFolder(_ context.Context, _, _ string, old, _ PackFolder) (PackFolder, error) {
	return PackFolder{Path: old.Path, FolderID: "z", ParentID: "elsewhere", Root: old.Root}, nil
}
