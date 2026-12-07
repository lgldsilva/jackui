//go:build drivelive

// Live probe against the REAL Google Drive API. Never part of the normal
// suite: it runs only with the drivelive build tag and its variables set,
// and it touches nothing outside the folder it is given, deleting every
// file it created when it ends.
//
//	JACKUI_DRIVE_LIVE_TOKEN    OAuth access token with the drive scope
//	                           (e.g. gcloud auth print-access-token, or the
//	                           OAuth playground) for a TEST account
//	JACKUI_DRIVE_LIVE_ACCOUNT  that account's e-mail (/about emailAddress)
//	JACKUI_DRIVE_LIVE_FOLDER   id of an EMPTY test folder it may write in
//	JACKUI_DRIVE_LIVE_DRIVE_ID shared drive id when the folder lives in one
//
//	go test ./internal/publicationdrive -tags drivelive -run '^TestLive' -count=1 -v -timeout 10m
//
// What it settles, which the fake Drive could only assume: the folder check
// (ownedByMe / canAddChildren / driveId as the real API reports them), an
// upload's completion carrying headRevisionId, pinning (keepForever) and the
// exact-revision readback, and the lost-acknowledgement recovery — that the
// update session's completion reports the revision it created and that Drive
// creates a new revision for IDENTICAL bytes.
package publicationdrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type liveEnv struct {
	token, account string
	dest           DriveDestination
}

func liveConfig(t *testing.T) liveEnv {
	t.Helper()
	e := liveEnv{token: os.Getenv("JACKUI_DRIVE_LIVE_TOKEN"), account: os.Getenv("JACKUI_DRIVE_LIVE_ACCOUNT"),
		dest: DriveDestination{FolderID: os.Getenv("JACKUI_DRIVE_LIVE_FOLDER"), DriveID: os.Getenv("JACKUI_DRIVE_LIVE_DRIVE_ID")}}
	if e.token == "" || e.account == "" || e.dest.FolderID == "" {
		t.Skip("set JACKUI_DRIVE_LIVE_TOKEN, JACKUI_DRIVE_LIVE_ACCOUNT and JACKUI_DRIVE_LIVE_FOLDER")
	}
	return e
}

type liveGuard struct {
	logical string
	dest    DriveDestination
}

func (g liveGuard) ResolveDriveDestination(_ context.Context, _, logical string) (DriveDestination, error) {
	if logical != g.logical {
		return DriveDestination{}, ErrDestinationUnknown
	}
	return g.dest, nil
}

// lossyTransport drops the response of the first data PUT that Drive
// answered with success: the upload completed on Drive, the adapter never
// learns it — a real lost acknowledgement.
type lossyTransport struct {
	base    http.RoundTripper
	mu      sync.Mutex
	armed   bool
	dropped bool
}

func (l *lossyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.base.RoundTrip(r)
	if err != nil {
		return resp, err
	}
	cr := r.Header.Get("Content-Range")
	isData := r.Method == http.MethodPut && strings.HasPrefix(cr, "bytes ") && !strings.HasPrefix(cr, "bytes */")
	l.mu.Lock()
	drop := l.armed && !l.dropped && isData && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated)
	if drop {
		l.dropped = true
	}
	l.mu.Unlock()
	if drop {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		return nil, errors.New("live probe: acknowledgement dropped on purpose")
	}
	return resp, nil
}

func (e liveEnv) provider(state StateStore, tr http.RoundTripper) *Provider {
	// A client Timeout is required: the adapter refuses a custom RoundTripper
	// (the lossy one) it cannot bound itself.
	return &Provider{Client: &http.Client{Transport: tr, Timeout: 5 * time.Minute}, Token: e.token, State: state, EnableWrites: true,
		DestinationGuard: liveGuard{logical: "live-probe", dest: e.dest}}
}

// raw calls the Drive API directly, for what the adapter deliberately does
// not do (listing revisions, deleting the probe's own files).
func (e liveEnv) raw(t *testing.T, method, path string, out any) int {
	t.Helper()
	req, err := http.NewRequest(method, defaultAPI+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	if out != nil && resp.StatusCode/100 == 2 {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatal(err)
		}
	}
	return resp.StatusCode
}

func (e liveEnv) cleanup(t *testing.T, ids *[]string) {
	t.Cleanup(func() {
		for _, id := range *ids {
			if id == "" {
				continue
			}
			code := e.raw(t, http.MethodDelete, "/files/"+url.PathEscape(id)+"?supportsAllDrives=true", nil)
			t.Logf("cleanup: DELETE %s → %d", id, code)
		}
	})
}

type liveRevisions struct {
	Revisions []struct {
		ID   string `json:"id"`
		Keep bool   `json:"keepForever"`
		Size string `json:"size"`
	} `json:"revisions"`
}

func liveBody(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 256<<10)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// readBack reads the exact revision through the adapter and compares it.
func readBack(t *testing.T, p *Provider, account, file, revision string, want []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	rc, err := p.OpenVersion(ctx, account, file, revision)
	if err != nil {
		t.Fatalf("OpenVersion %s@%s: %v", file, revision, err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != sha256.Sum256(want) {
		t.Fatalf("revision %s holds %d bytes sha256 %s, want the uploaded %d bytes", revision, len(got),
			hex.EncodeToString(func() []byte { s := sha256.Sum256(got); return s[:] }()), len(want))
	}
}

func TestLiveFolderCheck(t *testing.T) {
	e := liveConfig(t)
	p := e.provider(&memoryState{}, http.DefaultTransport)
	if err := p.CheckFolder(context.Background(), e.account, e.dest); err != nil {
		t.Fatalf("CheckFolder of the test folder: %v (ownedByMe / canAddChildren / driveId as Drive reports them)", err)
	}
	wrong := e.dest
	wrong.DriveID = "0AAAAAAAAAAAAUk9PVA" // a drive id the folder is not in
	if err := p.CheckFolder(context.Background(), e.account, wrong); !errors.Is(err, ErrDestinationInvalid) {
		t.Fatalf("CheckFolder with another drive id: %v, want ErrDestinationInvalid", err)
	}
	if err := p.CheckFolder(context.Background(), "someone-else@example.invalid", e.dest); err == nil {
		t.Fatal("CheckFolder accepted another account")
	}
}

func TestLiveUploadPinsAndReadsBackTheExactRevision(t *testing.T) {
	e := liveConfig(t)
	var created []string
	e.cleanup(t, &created)
	state := &memoryState{}
	p := e.provider(state, http.DefaultTransport)
	body := liveBody(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	remote, err := p.Upload(ctx, e.account, "live-probe", "live-probe-"+time.Now().UTC().Format("20060102T150405.000"), int64(len(body)), bytes.NewReader(body))
	created = append(created, remote.ObjectID, state.state.FileID)
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if remote.ObjectID == "" || remote.Version == "" {
		t.Fatalf("remote=%+v, want the file and the revision the completion reported", remote)
	}
	readBack(t, p, e.account, remote.ObjectID, remote.Version, body)
	if err := p.CheckFolder(ctx, e.account, DriveDestination{FolderID: remote.ObjectID, DriveID: e.dest.DriveID}); !errors.Is(err, ErrDestinationInvalid) {
		t.Fatalf("CheckFolder of a plain file: %v, want ErrDestinationInvalid", err)
	}
	t.Logf("upload: file %s revision %s pinned and read back", remote.ObjectID, remote.Version)
}

// The real lost acknowledgement: the first completion is dropped on the
// wire; the retry must recover by a NEW revision of the same file holding
// the same bytes, and pin and read back exactly that one.
func TestLiveLostAcknowledgementIsRecoveredByANewRevision(t *testing.T) {
	e := liveConfig(t)
	var created []string
	e.cleanup(t, &created)
	state := &memoryState{}
	lossy := &lossyTransport{base: http.DefaultTransport, armed: true}
	p := e.provider(state, lossy)
	body := liveBody(t)
	key := "live-probe-lostack-" + time.Now().UTC().Format("20060102T150405.000")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	_, err := p.Upload(ctx, e.account, "live-probe", key, int64(len(body)), bytes.NewReader(body))
	created = append(created, state.state.FileID)
	if err == nil || !lossy.dropped {
		t.Fatalf("first Upload err=%v dropped=%t, want the dropped acknowledgement", err, lossy.dropped)
	}
	t.Logf("first attempt (ack dropped): %v; journal=%+v", err, redactedState(state.state))

	remote, err := p.Upload(ctx, e.account, "live-probe", key, int64(len(body)), bytes.NewReader(body))
	if err != nil {
		t.Fatalf("recovery Upload: %v (ErrRevisionUnproven here means the real completion did not prove the revision)", err)
	}
	if remote.ObjectID != state.state.FileID || remote.Version == "" {
		t.Fatalf("remote=%+v journal file %s, want the same file at a proven revision", remote, state.state.FileID)
	}
	var revs liveRevisions
	if code := e.raw(t, http.MethodGet, "/files/"+url.PathEscape(remote.ObjectID)+"/revisions?fields=revisions(id,keepForever,size)", &revs); code != http.StatusOK {
		t.Fatalf("list revisions → %d", code)
	}
	t.Logf("revisions after recovery: %+v", revs.Revisions)
	if len(revs.Revisions) < 2 {
		t.Fatalf("revisions=%d, want the original plus a NEW one for identical bytes", len(revs.Revisions))
	}
	pinned := 0
	for _, r := range revs.Revisions {
		if r.Keep {
			pinned++
			if r.ID != remote.Version {
				t.Fatalf("pinned revision %s, want only the recovered %s", r.ID, remote.Version)
			}
		}
	}
	if pinned != 1 {
		t.Fatalf("pinned revisions=%d, want exactly the recovered one", pinned)
	}
	readBack(t, p, e.account, remote.ObjectID, remote.Version, body)
	t.Logf("lost ack recovered: file %s new revision %s", remote.ObjectID, remote.Version)
}

// redactedState hides the resumable session URL (a bearer secret).
func redactedState(s UploadState) UploadState {
	if s.SessionURL != "" {
		s.SessionURL = "<redacted>"
	}
	return s
}
