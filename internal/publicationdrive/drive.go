// Package publicationdrive implements a capability-gated Google Drive v3
// adapter for blob files. Upload state is persisted before network side effects;
// resumable session URLs are bearer secrets and SQLStateStore encrypts them.
// A lost upload acknowledgement is recovered by uploading a new revision of
// the same file id (recoverWithNewRevision); SQLDestinationGuard (migration
// 0024) is the production DestinationGuard and SQLAuthorizer (migration
// 0025, per-destination grants) the production publicationintent.Authorizer.
//
// EXPERIMENTAL and not wired: nothing in cmd/ constructs a Provider,
// SQLStateStore, SQLDestinationGuard or SQLAuthorizer. No test contacts the real Drive API;
// the network tests use an httptest fake (AllowLoopbackHTTP), so how the real
// Drive answers an update session's completion is unverified.
package publicationdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

var (
	ErrUnsupported = errors.New("Google Drive operation unavailable or unsupported")
	ErrTransport   = errors.New("Google Drive transport failed")
	// ErrDestinationChanged: the persisted session was opened for another
	// physical folder/drive than the one the logical destination resolves to
	// now. Nothing is sent until an operator reconciles the remap.
	ErrDestinationChanged = errors.New("Drive destination changed since the upload session was opened")
	// ErrRevisionUnproven: nothing proves which revision this call's bytes
	// created — a completion that does not report it, or a fresh update
	// session that is already complete. Pinning the current head could
	// authenticate someone else's bytes, so nothing is adopted. A lost
	// acknowledgement (the object exists, the journal holds no revision) is
	// NOT this error: the body is uploaded again as a new revision
	// (recoverWithNewRevision); this error is left for the next attempt.
	ErrRevisionUnproven = errors.New("Drive upload recovery without evidence of the created revision")
	// ErrStalled: a request body or response body stopped making progress for
	// longer than the streaming idle timeout.
	ErrStalled = errors.New("Drive transfer stalled: no progress within the idle timeout")
	// ErrSourceFailed: the upload SOURCE (the staged body) failed to read
	// while Drive was receiving, for a reason that is neither the principal's
	// authorization nor a cancellation or deadline. The body's own message
	// is never published: it may carry a path, a session URL or a token.
	ErrSourceFailed = errors.New("Drive upload source failed to read")
	// ErrSourceUnsettled: Drive answered success for the data PUT while the
	// source was not proven to have been read to its end cleanly — a read of
	// the body was still in course, or the bytes the COMPLETED reads delivered
	// do not add up to the remainder the adapter announced, or a failure was
	// recorded. The transport may hand over the response before its writer
	// returns from the body's Read, so a success seen then proves nothing
	// about the source: it is refused, nothing is journaled, and the bytes
	// already sent cannot be recalled.
	ErrSourceUnsettled = errors.New("Drive answered before the upload source was fully and cleanly read; success not accepted")
)

const defaultAPI = "https://www.googleapis.com/drive/v3"

// Transport timeouts bound connection setup and the server's response headers.
// Body streaming is deliberately not bounded by http.Client.Timeout: a large
// resumable upload legitimately exceeds any fixed wall-clock limit. Instead every
// request carries a streaming idle timeout (StreamIdleTimeout): if no body byte
// is read or written for that long, the request context is cancelled. Without
// these, a server that accepts the connection and never answers — or stops
// mid-body — would hang an operation whose caller has no deadline, while the
// executor's lease heartbeat kept renewing the lease forever.
const (
	dialTimeout           = 10 * time.Second
	tlsHandshakeTimeout   = 10 * time.Second
	responseHeaderTimeout = 30 * time.Second
	idleConnTimeout       = 90 * time.Second
	expectContinueTimeout = time.Second
	defaultStreamIdle     = 60 * time.Second
)

var boundedTransport = &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   tlsHandshakeTimeout,
	ResponseHeaderTimeout: responseHeaderTimeout,
	IdleConnTimeout:       idleConnTimeout,
	ExpectContinueTimeout: expectContinueTimeout,
	MaxIdleConnsPerHost:   4,
}

type DriveDestination struct {
	FolderID string
	DriveID  string
}
type DestinationGuard interface {
	ResolveDriveDestination(ctx context.Context, accountID, logicalDestinationID string) (DriveDestination, error)
}

type Provider struct {
	Client    *http.Client
	BaseURL   string
	UploadURL string // separate upload host; useful for httptest and enterprise proxies
	Token     string
	// Tokens, when set, supplies a fresh access token for every request
	// (RefreshTokenSource in production) and Token is ignored.
	Tokens TokenSource
	State  StateStore
	// AllowLoopbackHTTP is test-only: it accepts plain http://127.0.0.1|::1
	// origins so httptest can stand in for the API. Never set it in production:
	// a misconfigured BaseURL would send the bearer token in cleartext to a
	// local process.
	AllowLoopbackHTTP bool
	DestinationGuard  DestinationGuard
	EnableWrites      bool // explicit opt-in; default false
	// StreamIdleTimeout bounds the time any request may go without body
	// progress. Zero means defaultStreamIdle; it is a field only so tests can
	// shorten it.
	StreamIdleTimeout time.Duration
}

func (p *Provider) idleTimeout() time.Duration {
	if p.StreamIdleTimeout > 0 {
		return p.StreamIdleTimeout
	}
	return defaultStreamIdle
}

// boundedClient returns a copy of the caller's client that never follows
// redirects and whose transport is bounded. A nil client gets the package
// transport. An *http.Transport (including http.DefaultTransport, which has no
// timeouts of its own) is cloned and given dial/TLS/response-header bounds it
// lacks; the caller's transport is never mutated. Any other client must bound
// itself (an overall Timeout or a non-nil custom transport with
// StreamIdleTimeout still applying), otherwise it is refused.
func boundedClient(c *http.Client) (*http.Client, error) {
	if c == nil {
		c = &http.Client{Transport: boundedTransport}
	} else {
		switch tr := c.Transport.(type) {
		case *http.Transport:
			bounded, err := boundedTransportOf(tr)
			if err != nil {
				return nil, err
			}
			c = &http.Client{Transport: bounded, Timeout: c.Timeout, Jar: c.Jar}
		case nil:
			if c.Timeout <= 0 {
				return nil, ErrUnsupported
			}
		default:
			if c.Timeout <= 0 {
				return nil, ErrUnsupported
			}
		}
	}
	safe := *c
	safe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &safe, nil
}

// boundedTransportOf clones tr and fills in every missing bound.
func boundedTransportOf(tr *http.Transport) (*http.Transport, error) {
	if tr == nil {
		return nil, ErrUnsupported
	}
	clone := tr.Clone()
	if clone.ResponseHeaderTimeout <= 0 {
		clone.ResponseHeaderTimeout = responseHeaderTimeout
	}
	if clone.TLSHandshakeTimeout <= 0 {
		clone.TLSHandshakeTimeout = tlsHandshakeTimeout
	}
	if clone.DialContext == nil && clone.DialTLSContext == nil {
		clone.DialContext = (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext
	}
	if clone.IdleConnTimeout <= 0 {
		clone.IdleConnTimeout = idleConnTimeout
	}
	if clone.ExpectContinueTimeout <= 0 {
		clone.ExpectContinueTimeout = expectContinueTimeout
	}
	return clone, nil
}

func (p *Provider) config() (*http.Client, string, string, error) {
	if p == nil || (strings.TrimSpace(p.Token) == "" && p.Tokens == nil) || p.State == nil {
		return nil, "", "", ErrUnsupported
	}
	c, err := boundedClient(p.Client)
	if err != nil {
		return nil, "", "", err
	}
	if p.Tokens != nil {
		// Every request carries the source's current token, overriding the
		// static Token header the call sites set.
		base := c.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		c.Transport = &bearerTransport{base: base, src: p.Tokens}
	}
	base := strings.TrimRight(p.BaseURL, "/")
	if base == "" {
		base = defaultAPI
	}
	u, err := url.Parse(base)
	if err != nil || !p.trustedOrigin(u) {
		return nil, "", "", ErrUnsupported
	}
	upload := strings.TrimRight(p.UploadURL, "/")
	if upload == "" {
		upload = strings.Replace(base, "/drive/v3", "/upload/drive/v3", 1)
	}
	uu, err := url.Parse(upload)
	if err != nil || !p.trustedOrigin(uu) || uu.Scheme != u.Scheme || !strings.EqualFold(uu.Hostname(), u.Hostname()) {
		return nil, "", "", ErrUnsupported
	}
	return c, base, upload, nil
}
func isLoopback(host string) bool { return host == "127.0.0.1" || host == "::1" }
func (p *Provider) trustedOrigin(u *url.URL) bool {
	if u == nil {
		return false
	}
	if u.Scheme == "https" && strings.EqualFold(u.Hostname(), "www.googleapis.com") {
		return true
	}
	return p.AllowLoopbackHTTP && u.Scheme == "http" && isLoopback(u.Hostname())
}

// Capabilities are advertised only when durable operation state is available.
// Drive's pre-generated file ID makes create idempotent (documented retry 409);
// exact revision download is separately gated by Keep Forever confirmation.
func (p *Provider) Capabilities(ctx context.Context, account string) (publicationintent.Capabilities, error) {
	if ctx == nil || strings.TrimSpace(account) == "" {
		return publicationintent.Capabilities{}, ErrUnsupported
	}
	if _, _, _, err := p.config(); err != nil {
		return publicationintent.Capabilities{}, err
	}
	if !p.EnableWrites || p.DestinationGuard == nil {
		return publicationintent.Capabilities{}, nil
	}
	return publicationintent.Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, nil
}

// sessionState resolves the physical destination and loads the persisted
// session, rejecting — before any call that writes or reads the object (the
// guard's own read-only checks aside) — a session that was opened for another
// folder/drive (logical destination remapped, object moved).
func (p *Provider) sessionState(ctx context.Context, account, destination, key string) (DriveDestination, UploadState, error) {
	physical, err := p.resolveDestination(ctx, account, destination)
	if err != nil {
		return DriveDestination{}, UploadState{}, err
	}
	state, err := p.State.Load(ctx, account, destination, key)
	if err != nil {
		return DriveDestination{}, UploadState{}, err
	}
	if state.FileID != "" && !state.MatchesDestination(physical) {
		return DriveDestination{}, UploadState{}, ErrDestinationChanged
	}
	return physical, state, nil
}

// LookupByIdempotencyKey recovers a completed create. The revision returned is
// always the one the journal recorded for this operation's bytes, never the
// file's current head. Without that evidence the caller is told "not found":
// Upload then resumes the session, or — the create completed but its
// acknowledgement was lost — uploads the body again as a new revision whose
// completion response is the evidence (recoverWithNewRevision).
func (p *Provider) LookupByIdempotencyKey(ctx context.Context, account, destination, key string) (publicationintent.RemoteObject, bool, error) {
	client, base, _, err := p.config()
	if err != nil || ctx == nil || account == "" || destination == "" || key == "" {
		return publicationintent.RemoteObject{}, false, ErrUnsupported
	}
	if !p.EnableWrites || p.DestinationGuard == nil {
		return publicationintent.RemoteObject{}, false, ErrUnsupported
	}
	physical, state, err := p.sessionState(ctx, account, destination, key)
	if err != nil {
		return publicationintent.RemoteObject{}, false, err
	}
	if state.FileID == "" {
		return publicationintent.RemoteObject{}, false, nil
	}
	if state.RevisionID == "" {
		// No evidence of the revision this operation created: "not found",
		// so Upload resumes the session or recovers with a new revision.
		return publicationintent.RemoteObject{}, false, nil
	}
	if err := p.checkAccount(ctx, client, base, account); err != nil {
		return publicationintent.RemoteObject{}, false, err
	}
	meta, err := p.getFile(ctx, client, base, account, state.FileID)
	if isHTTP(err, http.StatusNotFound) {
		return publicationintent.RemoteObject{}, false, nil
	}
	if err != nil {
		return publicationintent.RemoteObject{}, false, err
	}
	if err := inDestination(meta, physical); err != nil {
		return publicationintent.RemoteObject{}, false, err
	}
	revision, err := p.pinRevision(ctx, client, base, account, meta, state.RevisionID, -1, physical)
	if err != nil {
		return publicationintent.RemoteObject{}, false, err
	}
	return publicationintent.RemoteObject{AccountID: account, ObjectID: meta.ID, Version: revision}, true, nil
}

func (p *Provider) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	client, base, uploadBase, err := p.config()
	if err != nil || ctx == nil || account == "" || destination == "" || key == "" || size < 0 || body == nil {
		return publicationintent.RemoteObject{}, ErrUnsupported
	}
	if !p.EnableWrites || p.DestinationGuard == nil {
		return publicationintent.RemoteObject{}, ErrUnsupported
	}
	physical, state, err := p.sessionState(ctx, account, destination, key)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if err := p.checkAccount(ctx, client, base, account); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	op := uploadOp{c: client, base: base, uploadBase: uploadBase, account: account, destination: destination, key: key, size: size, physical: physical}
	if state.FileID == "" {
		state.FolderID, state.DriveID = physical.FolderID, physical.DriveID
		state.FileID, err = p.generateID(ctx, client, base)
		if err != nil {
			return publicationintent.RemoteObject{}, err
		}
		if err := p.saveState(ctx, account, destination, key, state); err != nil {
			return publicationintent.RemoteObject{}, err
		} // durable before initiation
	}
	if state.SessionURL == "" {
		state.SessionURL, err = p.reinitiate(ctx, client, uploadBase, state.FileID, physical.FolderID, key, size)
		if isHTTP(err, http.StatusConflict) {
			return p.reconcile(ctx, op, state, body, nil)
		}
		if err != nil {
			return publicationintent.RemoteObject{}, err
		}
		if err := p.saveState(ctx, account, destination, key, state); err != nil {
			return publicationintent.RemoteObject{}, err
		}
	}
	if !p.validSessionURL(state.SessionURL, uploadBase) {
		return publicationintent.RemoteObject{}, ErrUnsupported
	}
	remote, consumed, err := p.transfer(ctx, client, uploadBase, state.SessionURL, state.FileID, size, body)
	var expired *sessionExpiredError
	if errors.As(err, &expired) && !expired.consumed {
		// Only the status probe (sent before any body byte is read) may restart
		// internally; the body is still at byte zero.
		state.SessionURL, err = p.reinitiate(ctx, client, uploadBase, state.FileID, physical.FolderID, key, size)
		if isHTTP(err, http.StatusConflict) {
			return p.reconcile(ctx, op, state, body, nil)
		}
		if err != nil {
			return publicationintent.RemoteObject{}, err
		}
		if err = p.saveState(ctx, account, destination, key, state); err != nil {
			return publicationintent.RemoteObject{}, err
		}
		remote, consumed, err = p.transfer(ctx, client, uploadBase, state.SessionURL, state.FileID, size, body)
	}
	// Drive's documented 409 is a reconciliation only when THIS call read no
	// body (the probe, or a re-initiation after it). A 409 from the data PUT
	// (consumed) arrives after the body was sent: it is a conflict to surface,
	// never ErrCompletionReconciled, whose contract says the body was not read
	// and whose streaming handling skips Verify.
	if isHTTP(err, http.StatusConflict) && !consumed {
		return p.reconcile(ctx, op, state, body, nil)
	}
	// A 404 after body bytes were consumed is returned as sessionExpiredError
	// (RestartFromSource): the caller restarts from byte zero of its snapshot.
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if remote.ID != state.FileID || remote.Size != size {
		return publicationintent.RemoteObject{}, errors.New("Drive upload response identity or size mismatch")
	}
	if !consumed {
		return p.reconcile(ctx, op, state, body, &remote)
	}
	return p.finishUpload(ctx, op, state, remote)
}

// uploadOp is one Upload's resolved operation.
type uploadOp struct {
	c                                           *http.Client
	base, uploadBase, account, destination, key string
	size                                        int64
	physical                                    DriveDestination
}

// finishUpload takes the revision Drive created for THIS call's bytes from
// the completion response itself, journals it before anything else, then
// pins it while it is still the head.
func (p *Provider) finishUpload(ctx context.Context, op uploadOp, state UploadState, remote fileMeta) (publicationintent.RemoteObject, error) {
	if remote.HeadRevisionID == "" || remote.HeadRevisionID == state.UnprovenHead {
		// No revision, or the head a recovery found before its update (on
		// this call or a resumed one): nothing proves it is these bytes'.
		return publicationintent.RemoteObject{}, ErrRevisionUnproven
	}
	state.RevisionID = remote.HeadRevisionID
	if err := p.saveState(ctx, op.account, op.destination, op.key, state); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	meta, err := p.getFile(ctx, op.c, op.base, op.account, remote.ID)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	revision, err := p.pinRevision(ctx, op.c, op.base, op.account, meta, remote.HeadRevisionID, op.size, op.physical)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	return publicationintent.RemoteObject{AccountID: op.account, ObjectID: remote.ID, Version: revision}, nil
}

// reconcile handles an upload whose object already exists while THIS call
// read no body: a completed session's status probe (probe != nil) or a 409
// for the pre-generated id. With the revision journaled it is an explicit
// reconciliation of exactly that revision; without it (the acknowledgement
// was lost) the body — still unread — is uploaded again as a new revision.
func (p *Provider) reconcile(ctx context.Context, op uploadOp, state UploadState, body io.Reader, probe *fileMeta) (publicationintent.RemoteObject, error) {
	if state.RevisionID == "" {
		return p.recoverWithNewRevision(ctx, op, state, body)
	}
	if probe != nil {
		return p.reconcileCompletedSession(ctx, op.c, op.base, op.account, state, probe.HeadRevisionID, op.size, op.physical)
	}
	return p.reconcileExisting(ctx, op.c, op.base, op.account, state, op.size, op.physical)
}

// recoverWithNewRevision recovers a lost acknowledgement without adopting
// anything: the file this operation created holds a revision no journal
// proves, so the body is uploaded again through a resumable UPDATE session
// on the same file id, and the revision is taken from that completion
// response (finishUpload). The head found before the update — the unproven
// revision — is journaled WITH the update session (UnprovenHead), so a
// completion naming it is refused on this call and on any later attempt
// that resumes the session; it is never journaled as this operation's
// revision or pinned (Drive drops unpinned revisions on its own schedule).
// Only the latest unproven head is kept. The file
// must still be in the authorized destination; every effect is authorized
// and the update session is journaled before any byte is sent. A lost
// acknowledgement of the update itself recovers the same way next time.
//
// What it cannot exclude: the file exists and is reachable, so a third party
// that writes it between the update's commit and its completion response
// may be the revision that response names (the create path has no such
// window: the file does not exist yet); and the file may be moved out of
// the destination after the check and before the data PUT — the bytes are
// then written there, though pinRevision refuses to attest them.
func (p *Provider) recoverWithNewRevision(ctx context.Context, op uploadOp, state UploadState, body io.Reader) (publicationintent.RemoteObject, error) {
	meta, err := p.getFile(ctx, op.c, op.base, op.account, state.FileID)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if err := inDestination(meta, op.physical); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if meta.HeadRevisionID == "" {
		// Without the head the update would supersede, nothing could tell a
		// completion naming it from this call's own revision.
		return publicationintent.RemoteObject{}, ErrRevisionUnproven
	}
	if err := p.authorizeEffect(ctx); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	session, err := p.initiateUpdate(ctx, op.c, op.uploadBase, state.FileID, op.size)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	state.SessionURL, state.UnprovenHead = session, meta.HeadRevisionID
	if err := p.saveState(ctx, op.account, op.destination, op.key, state); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	remote, consumed, err := p.transfer(ctx, op.c, op.uploadBase, session, state.FileID, op.size, body)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if !consumed || remote.ID != state.FileID || remote.Size != op.size {
		// A fresh update session already complete, or an answer for another
		// object: nothing proves which revision is this call's. (A completion
		// naming the unproven head is refused by finishUpload.)
		return publicationintent.RemoteObject{}, ErrRevisionUnproven
	}
	return p.finishUpload(ctx, op, state, remote)
}

// initiateUpdate opens a resumable session that uploads a new revision of
// an existing file, changing none of its metadata.
func (p *Provider) initiateUpdate(ctx context.Context, c *http.Client, uploadBase, id string, size int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, uploadBase+"/files/"+url.PathEscape(id)+"?uploadType=resumable&fields=id%2Csize%2CheadRevisionId&supportsAllDrives=true", strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", httpStatus(resp)
	}
	location := resp.Header.Get("Location")
	if !p.validSessionURL(location, uploadBase) {
		return "", errors.New("Drive returned untrusted resumable session URL")
	}
	return location, nil
}

type fileMeta struct {
	ID             string   `json:"id"`
	Size           int64    `json:"size,string"`
	MimeType       string   `json:"mimeType"`
	HeadRevisionID string   `json:"headRevisionId"`
	Parents        []string `json:"parents"`
	Trashed        bool     `json:"trashed"`
	DriveID        string   `json:"driveId"`
}

func (p *Provider) resolveDestination(ctx context.Context, account, logical string) (DriveDestination, error) {
	if p == nil || p.DestinationGuard == nil || ctx == nil || account == "" || logical == "" {
		return DriveDestination{}, ErrUnsupported
	}
	d, err := p.DestinationGuard.ResolveDriveDestination(ctx, account, logical)
	if err != nil {
		return DriveDestination{}, err
	}
	if d.FolderID == "" {
		return DriveDestination{}, ErrUnsupported
	}
	return d, nil
}

// inDestination reports whether the object currently lives in the authorized
// physical destination and is not trashed.
func inDestination(m fileMeta, d DriveDestination) error {
	if m.Trashed || !containsString(m.Parents, d.FolderID) || (d.DriveID != "" && m.DriveID != d.DriveID) {
		return errors.New("Drive object is outside authorized destination")
	}
	return nil
}
func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// do executes one request under the streaming idle timeout: progress on the
// request body or the response body postpones it; a stall cancels the context
// and surfaces ErrStalled. The returned body must be closed by the caller.
func (p *Provider) do(ctx context.Context, c *http.Client, req *http.Request) (*http.Response, error) {
	watchCtx, watch := newStreamWatch(ctx, p.idleTimeout())
	req = req.WithContext(watchCtx)
	if req.Body != nil {
		// Request body: only progress is tracked. It must not stop the watch at
		// EOF — the response has not arrived yet and the context must live on.
		req.Body = &progressReader{r: req.Body, w: watch}
	}
	resp, err := c.Do(req)
	if err != nil {
		watch.stop()
		if watch.isStalled() {
			return nil, ErrStalled
		}
		return nil, sanitizeTransport(err)
	}
	resp.Body = &progressBody{r: resp.Body, w: watch}
	return resp, nil
}

func (p *Provider) getFile(ctx context.Context, c *http.Client, base, account, id string) (fileMeta, error) {
	if err := p.checkAccount(ctx, c, base, account); err != nil {
		return fileMeta{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/files/"+url.PathEscape(id)+"?fields=id%2Csize%2CmimeType%2CheadRevisionId%2Cparents%2Ctrashed%2CdriveId&supportsAllDrives=true", nil)
	if err != nil {
		return fileMeta{}, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return fileMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fileMeta{}, httpStatus(resp)
	}
	var m fileMeta
	dec := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	if err := dec.Decode(&m); err != nil {
		return fileMeta{}, err
	}
	if m.ID != id || m.Size < 0 || m.Trashed {
		return fileMeta{}, errors.New("invalid or trashed Drive metadata response")
	}
	return m, nil
}
func (p *Provider) checkAccount(ctx context.Context, c *http.Client, base, account string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/about?fields=user(emailAddress)", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpStatus(resp)
	}
	var b struct {
		User struct {
			Email string `json:"emailAddress"`
		} `json:"user"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&b); err != nil {
		return err
	}
	if !strings.EqualFold(b.User.Email, account) {
		return errors.New("Drive authenticated account mismatch")
	}
	return nil
}
func (p *Provider) generateID(ctx context.Context, c *http.Client, base string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/files/generateIds?count=1&space=drive", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", httpStatus(resp)
	}
	var b struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&b); err != nil {
		return "", err
	}
	if len(b.IDs) != 1 || b.IDs[0] == "" {
		return "", errors.New("Drive generateIds returned invalid result")
	}
	return b.IDs[0], nil
}
func (p *Provider) initiate(ctx context.Context, c *http.Client, uploadBase, id, destination, key string, size int64) (string, error) {
	metadata, _ := json.Marshal(map[string]any{"id": id, "name": key, "parents": []string{destination}, "mimeType": "application/octet-stream"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadBase+"/files?uploadType=resumable&fields=id%2Csize%2CheadRevisionId&supportsAllDrives=true", bytes.NewReader(metadata))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/octet-stream")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return "", httpStatus(resp)
	}
	location := resp.Header.Get("Location")
	if !p.validSessionURL(location, uploadBase) {
		return "", errors.New("Drive returned untrusted resumable session URL")
	}
	return location, nil
}

// authorizeEffect re-checks the principal immediately before a mutation.
func (p *Provider) authorizeEffect(ctx context.Context) error {
	if err := publicationintent.AuthorizeEffect(ctx); err != nil {
		return fmt.Errorf("%w: %w", publicationintent.ErrUnauthorized, err)
	}
	return ctx.Err()
}

// reinitiate re-validates immediately before the session POST: the probe that
// precedes a re-initiation reads no body, so the per-read check cannot see a
// revocation that happened while it was in flight.
func (p *Provider) reinitiate(ctx context.Context, c *http.Client, uploadBase, id, folder, key string, size int64) (string, error) {
	if err := p.authorizeEffect(ctx); err != nil {
		return "", err
	}
	return p.initiate(ctx, c, uploadBase, id, folder, key, size)
}

// saveState re-validates immediately before every journal write, including the
// one that records a session URL obtained by a POST that was in flight when
// the principal was revoked.
func (p *Provider) saveState(ctx context.Context, account, destination, key string, state UploadState) error {
	if err := p.authorizeEffect(ctx); err != nil {
		return err
	}
	return p.State.Save(ctx, account, destination, key, state)
}

// reconcileExisting handles Drive's documented 409 (the pre-generated file id
// already exists) when the session is gone. Like the completed-session probe
// it reads no body, so it is reported as an explicit reconciliation. The file
// is accepted only with journal evidence of the revision this operation
// created. reconcile sends a journal without a revision to
// recoverWithNewRevision first, so the ErrRevisionUnproven branch below is a
// defensive guard, not a reachable path.
func (p *Provider) reconcileExisting(ctx context.Context, c *http.Client, base, account string, state UploadState, size int64, destination DriveDestination) (publicationintent.RemoteObject, error) {
	if state.RevisionID == "" {
		return publicationintent.RemoteObject{}, ErrRevisionUnproven
	}
	remote, err := p.reconcileJournaled(ctx, c, base, account, state, size, destination)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	return remote, fmt.Errorf("%w: Drive file %q already exists; revision %q pinned, awaiting exact readback", publicationintent.ErrCompletionReconciled, state.FileID, remote.Version)
}

// reconcileJournaled proves the journaled revision of this operation's file:
// size, destination, pinned (keepForever) and still the head.
func (p *Provider) reconcileJournaled(ctx context.Context, c *http.Client, base, account string, state UploadState, size int64, destination DriveDestination) (publicationintent.RemoteObject, error) {
	meta, err := p.getFile(ctx, c, base, account, state.FileID)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if meta.Size != size {
		return publicationintent.RemoteObject{}, errors.New("existing Drive object does not match the authorized target/size")
	}
	if err := inDestination(meta, destination); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	revision, err := p.pinRevision(ctx, c, base, account, meta, state.RevisionID, size, destination)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	return publicationintent.RemoteObject{AccountID: account, ObjectID: state.FileID, Version: revision}, nil
}
func (p *Provider) validSessionURL(raw, uploadBase string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" {
		return false
	}
	b, err := url.Parse(uploadBase)
	if err != nil {
		return false
	}
	return u.Scheme == b.Scheme && strings.EqualFold(u.Host, b.Host) && strings.HasPrefix(u.Path, "/")
}

// sessionExpiredError reports a 404 from the resumable session endpoint.
// consumed=false: the status probe (before any body byte) — safe to restart in
// place. consumed=true: the data PUT after body bytes were read — the caller
// must restart from byte zero of its source (RestartFromSource).
type sessionExpiredError struct{ consumed bool }

func (*sessionExpiredError) Error() string           { return "Drive resumable session expired" }
func (*sessionExpiredError) RestartFromSource() bool { return true }

// transfer resumes one resumable session. consumed reports whether THIS call
// sent body bytes to Drive: false means the status probe found the session
// already complete and the caller's body was never read (a lost final
// acknowledgement), which is a reconciliation, not an upload of this body.
func (p *Provider) transfer(ctx context.Context, c *http.Client, uploadBase, session, id string, size int64, body io.Reader) (remote fileMeta, consumed bool, err error) {
	if !p.validSessionURL(session, uploadBase) {
		return fileMeta{}, false, ErrUnsupported
	}
	// The body's own read failures are remembered, so a refusal the SOURCE
	// raised while Drive read (an authorization guard, a cancellation) keeps
	// its classification through the transport below.
	src := &bodyReadTracker{body: body}
	probe, err := http.NewRequestWithContext(ctx, http.MethodPut, session, nil)
	if err != nil {
		return fileMeta{}, false, err
	}
	probe.Header.Set("Authorization", "Bearer "+p.Token)
	probe.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
	resp, err := p.do(ctx, c, probe)
	if err != nil {
		return fileMeta{}, false, err
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		defer resp.Body.Close()
		meta, err := decodeUploadResponse(resp, id)
		return meta, false, err
	}
	if resp.StatusCode == http.StatusNotFound {
		defer resp.Body.Close()
		return fileMeta{}, false, &sessionExpiredError{}
	}
	if resp.StatusCode != 308 {
		defer resp.Body.Close()
		return fileMeta{}, false, httpStatus(resp)
	}
	offset := int64(0)
	if raw := resp.Header.Get("Range"); raw != "" {
		// "bytes=0-<end>": the acknowledged prefix, parsed explicitly instead of
		// with an Sscanf dummy variable, so the header's shape is not guessed at.
		_, rest, ok := strings.Cut(raw, "bytes=0-")
		end, parseErr := int64(-1), error(nil)
		if ok {
			end, parseErr = strconv.ParseInt(rest, 10, 64)
		}
		if !ok || parseErr != nil || end < 0 || end >= size {
			resp.Body.Close()
			return fileMeta{}, false, errors.New("invalid Drive resumable offset")
		}
		offset = end + 1
	}
	if err := resp.Body.Close(); err != nil {
		return fileMeta{}, false, err
	}
	if offset > 0 {
		_, copyErr := io.CopyN(io.Discard, src, offset)
		// A source that failed (an authorization guard, a cancellation, a
		// deadline, any other read error) is reported as itself, sanitized —
		// ALSO when CopyN reports success: it does once the count is reached,
		// even if the read that reached it returned a failure together with the
		// last bytes (n>0 with an error is legal for an io.Reader), and even
		// when that failure wraps io.EOF. The data PUT must not start on a
		// body that failed, whatever it would deliver on the next read.
		if failed := src.failure(); failed != nil {
			return fileMeta{}, false, failed
		}
		if copyErr != nil {
			return fileMeta{}, false, errors.New("staged source shorter than Drive acknowledged offset")
		}
	}
	remaining := size - offset
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, io.LimitReader(src, remaining))
	if err != nil {
		return fileMeta{}, false, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.ContentLength = remaining
	if remaining > 0 {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, size-1, size))
	} else {
		req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
	}
	src.beginPut()
	resp, err = p.do(ctx, c, req)
	if err != nil {
		// The transport reports a body that stopped producing bytes as a send
		// failure; when the cause was the source's own failure, that failure
		// is the result — never the sanitized transport error.
		src.stop()
		if failed := src.failure(); failed != nil {
			return fileMeta{}, true, failed
		}
		return fileMeta{}, true, err
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		// The response may arrive BEFORE the transport's writer returned from
		// the body's last Read. failure() only sees reads that returned, so a
		// clean-looking 200 proves nothing until the body is at rest and the
		// completed reads add up to the announced remainder. Otherwise the
		// success is refused: consumed (bytes were sent), no meta to journal.
		// Closing the response cancels the request's context and releases the
		// connection; the read in course is NOT waited for — it ends when the
		// source returns (a cooperative source, once its owner closes it; a
		// source stuck in Read keeps that transport goroutine) — and no new
		// read may begin (stop). Nothing here recalls the bytes already sent.
		if err := src.settle(remaining); err != nil {
			resp.Body.Close()
			return fileMeta{}, true, err
		}
		defer resp.Body.Close()
		meta, err := decodeUploadResponse(resp, id)
		return meta, true, err
	}
	src.stop()
	if failed := src.failure(); failed != nil {
		resp.Body.Close()
		return fileMeta{}, true, failed
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		// Body bytes may already have been consumed: never reuse this reader.
		return fileMeta{}, true, &sessionExpiredError{consumed: true}
	case http.StatusConflict:
		return fileMeta{}, true, httpStatus(resp)
	}
	return fileMeta{}, true, httpStatus(resp)
}

func decodeUploadResponse(resp *http.Response, id string) (fileMeta, error) {
	var m fileMeta
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&m); err != nil {
		return fileMeta{}, err
	}
	if m.ID != id {
		return fileMeta{}, errors.New("Drive resumable response returned unexpected file ID")
	}
	return m, nil
}

// reconcileCompletedSession handles a status probe that answered 200/201: the
// session is complete, so an object exists under this operation's pre-generated
// file id, but THIS call read none of the body. The file resource the probe
// returns carries the file's CURRENT head, which is not evidence of the
// revision this operation created: after a lost acknowledgement anyone may
// have rewritten the file, and a rewrite with identical bytes would pass the
// readback while being someone else's revision. The only acceptable revision
// is therefore the one ALREADY journaled for this operation (written from the
// completion response before a later failure). A head that differs from it is
// refused before any effect. A journal without a revision never gets here
// (reconcile sends it to recoverWithNewRevision); the ErrRevisionUnproven
// branch is a defensive guard that writes, adopts and pins nothing.
func (p *Provider) reconcileCompletedSession(ctx context.Context, c *http.Client, base, account string, state UploadState, probeHead string, size int64, destination DriveDestination) (publicationintent.RemoteObject, error) {
	if state.RevisionID == "" {
		return publicationintent.RemoteObject{}, ErrRevisionUnproven
	}
	if probeHead != "" && probeHead != state.RevisionID {
		return publicationintent.RemoteObject{}, errors.New("Drive head changed since the upload was journaled; revision unproven")
	}
	remote, err := p.reconcileJournaled(ctx, c, base, account, state, size, destination)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	return remote, fmt.Errorf("%w: Drive session for file %q was already complete; revision %q pinned, awaiting exact readback", publicationintent.ErrCompletionReconciled, state.FileID, remote.Version)
}

// pinRevision makes exactly `revisionID` retrievable (keepForever) and proves
// it is still the file's current head inside the authorized destination. The
// revision is taken from journal evidence or the upload response, never from a
// later "current head" query, so a same-size concurrent edit cannot be pinned
// under this operation's identity. wantSize < 0 skips the size comparison.
func (p *Provider) pinRevision(ctx context.Context, c *http.Client, base, account string, file fileMeta, revisionID string, wantSize int64, destination DriveDestination) (string, error) {
	if revisionID == "" {
		return "", ErrRevisionUnproven
	}
	if err := inDestination(file, destination); err != nil {
		return "", err
	}
	// The caller's metadata is fresh: a head that already differs from the
	// revision means the file was rewritten since; refuse before pinning
	// anything (not the foreign head, and not ours under a changed file).
	if file.HeadRevisionID != "" && file.HeadRevisionID != revisionID {
		return "", errors.New("Drive head changed during revision pin")
	}
	revision, err := p.getRevision(ctx, c, base, account, file.ID, revisionID)
	if err != nil {
		return "", err
	}
	if revision.Size != file.Size || (wantSize >= 0 && revision.Size != wantSize) {
		return "", errors.New("Drive revision size mismatch")
	}
	if !revision.Keep {
		if err := p.authorizeEffect(ctx); err != nil {
			return "", err
		}
		patchURL := base + "/files/" + url.PathEscape(file.ID) + "/revisions/" + url.PathEscape(revision.ID) + "?fields=id%2CkeepForever%2Csize&supportsAllDrives=true"
		patch, err := http.NewRequestWithContext(ctx, http.MethodPatch, patchURL, bytes.NewBufferString(`{"keepForever":true}`))
		if err != nil {
			return "", err
		}
		patch.Header.Set("Authorization", "Bearer "+p.Token)
		patch.Header.Set("Content-Type", "application/json")
		patched, err := p.do(ctx, c, patch)
		if err != nil {
			return "", err
		}
		var result revisionMeta
		decodeErr := json.NewDecoder(io.LimitReader(patched.Body, 64<<10)).Decode(&result)
		closeErr := patched.Body.Close()
		if decodeErr != nil {
			return "", decodeErr
		}
		if closeErr != nil {
			return "", closeErr
		}
		if patched.StatusCode != http.StatusOK {
			return "", httpStatus(patched)
		}
		if result.ID != revision.ID || !result.Keep || result.Size != revision.Size {
			return "", errors.New("Drive did not confirm immutable revision retention")
		}
	}
	latest, err := p.getFile(ctx, c, base, account, file.ID)
	if err != nil {
		return "", err
	}
	if err := inDestination(latest, destination); err != nil {
		return "", err
	}
	if latest.HeadRevisionID != revision.ID || latest.Size != revision.Size {
		return "", errors.New("Drive head changed during revision pin")
	}
	return revision.ID, nil
}

type revisionMeta struct {
	ID   string `json:"id"`
	Size int64  `json:"size,string"`
	Keep bool   `json:"keepForever"`
}

func (p *Provider) getRevision(ctx context.Context, c *http.Client, base, account, fileID, revisionID string) (revisionMeta, error) {
	if err := p.checkAccount(ctx, c, base, account); err != nil {
		return revisionMeta{}, err
	}
	u := base + "/files/" + url.PathEscape(fileID) + "/revisions/" + url.PathEscape(revisionID) + "?fields=id%2Csize%2CkeepForever&supportsAllDrives=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return revisionMeta{}, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return revisionMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return revisionMeta{}, httpStatus(resp)
	}
	var rev revisionMeta
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&rev); err != nil {
		return revisionMeta{}, err
	}
	if rev.ID != revisionID || rev.Size < 0 {
		return revisionMeta{}, errors.New("invalid Drive revision response")
	}
	return rev, nil
}

// Lookup returns the head revision metadata without mutating revision retention.
// It re-resolves the file's logical destination and the physical folder, so an
// object moved out of its authorized folder or trashed is rejected.
func (p *Provider) Lookup(ctx context.Context, accountID, objectID string) (publicationverify.Metadata, error) {
	c, base, _, err := p.config()
	if err != nil || ctx == nil || accountID == "" || objectID == "" {
		return publicationverify.Metadata{}, ErrUnsupported
	}
	physical, err := p.physicalForObject(ctx, c, base, accountID, objectID)
	if err != nil {
		return publicationverify.Metadata{}, err
	}
	m, err := p.getFile(ctx, c, base, accountID, objectID)
	if err != nil {
		return publicationverify.Metadata{}, err
	}
	if err := inDestination(m, physical); err != nil {
		return publicationverify.Metadata{}, err
	}
	if m.HeadRevisionID == "" {
		return publicationverify.Metadata{}, errors.New("Drive file has no head revision")
	}
	revision, err := p.getRevision(ctx, c, base, accountID, objectID, m.HeadRevisionID)
	if err != nil {
		return publicationverify.Metadata{}, err
	}
	if !revision.Keep || revision.Size != m.Size {
		return publicationverify.Metadata{}, errors.New("Drive head revision is not retained or size mismatched")
	}
	return publicationverify.Metadata{AccountID: accountID, ObjectID: m.ID, Version: m.HeadRevisionID, Size: revision.Size}, nil
}

// physicalForObject binds an object id to exactly one logical destination in
// the journal and resolves its current physical folder. It fails closed when the
// reverse lookup is missing or ambiguous, or when the destination no longer
// resolves.
func (p *Provider) physicalForObject(ctx context.Context, c *http.Client, base, accountID, objectID string) (DriveDestination, error) {
	destinationID, err := p.State.DestinationForFile(ctx, accountID, objectID)
	if err != nil {
		return DriveDestination{}, err
	}
	if destinationID == "" {
		return DriveDestination{}, ErrState
	}
	if err := p.checkAccount(ctx, c, base, accountID); err != nil {
		return DriveDestination{}, err
	}
	return p.resolveDestination(ctx, accountID, destinationID)
}

// OpenVersion returns the exact retained revision's bytes. Before opening any
// byte it revalidates the binding: authenticated account, journal destination,
// resolved physical folder/drive, object not trashed and still inside the
// folder, and the revision pinned (keepForever).
func (p *Provider) OpenVersion(ctx context.Context, accountID, objectID, revisionID string) (io.ReadCloser, error) {
	c, base, _, err := p.config()
	if err != nil || ctx == nil || accountID == "" || objectID == "" || revisionID == "" {
		return nil, ErrUnsupported
	}
	physical, err := p.physicalForObject(ctx, c, base, accountID, objectID)
	if err != nil {
		return nil, err
	}
	meta, err := p.getFile(ctx, c, base, accountID, objectID)
	if err != nil {
		return nil, err
	}
	if err := inDestination(meta, physical); err != nil {
		return nil, err
	}
	// Refuse an unpinned revision; Drive only guarantees retrievable blob bytes
	// for revisions whose keepForever property is true.
	revision, err := p.getRevision(ctx, c, base, accountID, objectID, revisionID)
	if err != nil {
		return nil, err
	}
	if revision.ID != revisionID || !revision.Keep {
		return nil, errors.New("Drive revision is not immutable/retained")
	}
	// The verifier supplies the exact revision ID persisted as Remote.Version.
	u := base + "/files/" + url.PathEscape(objectID) + "/revisions/" + url.PathEscape(revisionID) + "?alt=media&supportsAllDrives=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, httpStatus(resp)
	}
	return resp.Body, nil
}

// streamWatch cancels its context when no body progress happens for `idle`.
type streamWatch struct {
	idle    time.Duration
	cancel  context.CancelFunc
	mu      sync.Mutex
	last    time.Time
	stalled bool
	done    chan struct{}
	once    sync.Once
}

func newStreamWatch(parent context.Context, idle time.Duration) (context.Context, *streamWatch) {
	ctx, cancel := context.WithCancel(parent)
	w := &streamWatch{idle: idle, cancel: cancel, last: time.Now(), done: make(chan struct{})}
	go w.run()
	return ctx, w
}
func (w *streamWatch) run() {
	interval := w.idle / 4
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.done:
			return
		case <-ticker.C:
			w.mu.Lock()
			idleFor := time.Since(w.last)
			w.mu.Unlock()
			if idleFor > w.idle {
				w.mu.Lock()
				w.stalled = true
				w.mu.Unlock()
				w.cancel()
				return
			}
		}
	}
}
func (w *streamWatch) touch() {
	w.mu.Lock()
	w.last = time.Now()
	w.mu.Unlock()
}
func (w *streamWatch) stop() {
	w.once.Do(func() { close(w.done) })
	w.cancel()
}
func (w *streamWatch) isStalled() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.stalled
}

// progressReader wraps a request body and touches the watch on every byte.
type progressReader struct {
	r io.ReadCloser
	w *streamWatch
}

func (b *progressReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.w.touch()
	}
	return n, err
}
func (b *progressReader) Close() error { return b.r.Close() }

// progressBody wraps a response body, touching the watch on every byte and
// stopping it at EOF/error/Close (the exchange is over by then).
type progressBody struct {
	r interface {
		Read([]byte) (int, error)
	}
	w *streamWatch
}

func (b *progressBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if n > 0 {
		b.w.touch()
	}
	if err != nil {
		b.w.stop()
		if b.w.isStalled() {
			return n, ErrStalled
		}
	}
	return n, err
}
func (b *progressBody) Close() error {
	b.w.stop()
	if c, ok := b.r.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func sanitizeTransport(err error) error {
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("Drive request canceled: %w", context.Canceled)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("Drive request timed out: %w", context.DeadlineExceeded)
	}
	return ErrTransport
}

// bodyReadTracker remembers the FIRST error the upload BODY returned that is
// not a pure io.EOF, while the transport was reading it. A failure raised by
// the source — the publication authorization guard, a cancellation, a
// deadline, any other read error — would otherwise be lost twice: io.CopyN
// (the adapter's own over the acknowledged prefix, and the transport's own
// over each chunk) reports success once the count is reached, whatever came
// with the last bytes; and the client reports a body that stopped as a
// generic send error that sanitizeTransport turns into ErrTransport. Pure
// io.EOF is the one non-failure: identity, not errors.Is, because a
// composite errors.Join(io.EOF, ErrUnauthorized) satisfies errors.Is(err,
// io.EOF) and is a refusal. failure() maps the remembered error to a
// sanitized classification (refusal) or ErrSourceFailed; the raw text never
// leaves.
// The read may happen on the transport's goroutine, hence the mutex.
//
// The tracker also accounts for the data PUT: `counting` is set when the
// PUT starts, `putBytes` sums what the COMPLETED reads delivered since, and
// `inflight` counts the reads that began and have not returned. failure()
// only sees reads that returned — net/http may hand the adapter the response
// while its writer is still inside Read — so before a success is taken the
// adapter calls settle(remaining): no read in course, putBytes == remaining
// and no failure, or the success is refused (ErrSourceUnsettled). settle and
// stop also set `stopped`: a Read that begins afterwards returns
// errSourceStopped without touching the source, so nothing new is read from
// a body the adapter has given up on.
type bodyReadTracker struct {
	body io.Reader
	mu   sync.Mutex
	err  error
	// data PUT accounting
	counting bool
	stopped  bool
	inflight int
	putBytes int64
}

// errSourceStopped is what a Read gets once the adapter stopped the body.
// It is not recorded as a source failure: it is the adapter's own refusal.
var errSourceStopped = errors.New("Drive upload body is no longer readable")

func (t *bodyReadTracker) Read(p []byte) (int, error) {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return 0, errSourceStopped
	}
	t.inflight++
	t.mu.Unlock()
	n, err := t.body.Read(p)
	t.mu.Lock()
	t.inflight--
	if t.counting {
		t.putBytes += int64(n)
	}
	if err != nil && err != io.EOF && t.err == nil {
		t.err = err
	}
	t.mu.Unlock()
	return n, err
}

// beginPut starts the data PUT's accounting.
func (t *bodyReadTracker) beginPut() {
	t.mu.Lock()
	t.counting, t.putBytes = true, 0
	t.mu.Unlock()
}

// stop forbids new reads of the body (the adapter is done with it, or has
// given up on it). The read in course, if any, is not waited for: it ends
// when the source returns from it.
func (t *bodyReadTracker) stop() {
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()
}

// settle is the precondition for accepting the data PUT's success: the body
// is at rest (no read in course), the completed reads delivered exactly the
// announced remainder, and nothing failed. It stops the body either way.
func (t *bodyReadTracker) settle(remaining int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stopped = true
	if t.err != nil {
		return t.failureLocked()
	}
	if t.inflight > 0 || t.putBytes != remaining {
		return ErrSourceUnsettled
	}
	return nil
}

// failure is the body's own first failure, mapped to a sanitized error:
// the authorization, cancellation and deadline classifications are kept as
// fixed-text projections (never the body's message, never the raw cause's
// text — not through the message, Unwrap or errors.As); any other failure
// is the ErrSourceFailed sentinel's fixed text. Every projection also
// carries publicationintent.ErrStreamSource: the adapter is relaying the
// SOURCE verdict it witnessed itself, so UploadObserved must not repeat it
// (a repeated verdict would join a second line onto the caller's error).
// nil when the body never failed. The tracker never clears it: a reader
// may deliver bytes after failing, and a stream that failed once is not a
// source to publish from.
func (t *bodyReadTracker) failure() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.failureLocked()
}

// sourceFailureVerdict is the tracker's sanitized projection of a body
// failure: one fixed sentence plus the sentinel identities errors.Is may
// match (the classification and publicationintent.ErrStreamSource). It
// holds no wrapped error, so no path or token text is reachable through
// the returned tree.
type sourceFailureVerdict struct {
	text    string
	classes []error
}

func (e *sourceFailureVerdict) Error() string { return e.text }

func (e *sourceFailureVerdict) Is(target error) bool {
	for _, class := range e.classes {
		if class == target {
			return true
		}
	}
	return false
}

func (t *bodyReadTracker) failureLocked() error {
	err := t.err
	switch {
	case err == nil:
		return nil
	case errors.Is(err, publicationintent.ErrUnauthorized):
		return &sourceFailureVerdict{"Drive upload source refused to read", []error{publicationintent.ErrUnauthorized, publicationintent.ErrStreamSource}}
	case errors.Is(err, context.Canceled):
		return &sourceFailureVerdict{"Drive upload source canceled", []error{context.Canceled, publicationintent.ErrStreamSource}}
	case errors.Is(err, context.DeadlineExceeded):
		return &sourceFailureVerdict{"Drive upload source deadline", []error{context.DeadlineExceeded, publicationintent.ErrStreamSource}}
	}
	return &sourceFailureVerdict{ErrSourceFailed.Error(), []error{ErrSourceFailed, publicationintent.ErrStreamSource}}
}
func httpStatus(resp *http.Response) error {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return &apiError{status: resp.StatusCode}
}

// HTTPStatus reports the status of a sanitized Drive API error (it carries
// only the number: no URL, token or response body), so callers can classify a
// failure without parsing messages. false for any other error.
func HTTPStatus(err error) (int, bool) {
	var h *apiError
	if errors.As(err, &h) {
		return h.status, true
	}
	return 0, false
}

func isHTTP(err error, status int) bool {
	var h *apiError
	return errors.As(err, &h) && h.status == status
}

type apiError struct{ status int }

func (e *apiError) Error() string { return fmt.Sprintf("Drive API HTTP %d", e.status) }
