package cast

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/auth"
)

var (
	ErrForbidden    = errors.New("permission denied")
	ErrBusy         = errors.New("the TV is in use")
	ErrFormat       = errors.New("the TV cannot play this container (only mp4, m4v and mkv)")
	ErrContent      = errors.New("the file is neither active nor downloaded here")
	ErrNoSession    = errors.New("no such session")
	ErrClosed       = errors.New("the server is shutting down")
	ErrBadCommand   = errors.New("unknown command")
	ErrPendingOrder = errors.New("the TV is still busy with the previous command")
)

// File is one playable file as the media port serves it.
type File struct {
	Name string
	Size int64
	// Source tells the copy Stat read, for Open to stay on it while nobody can
	// say whether another one is allowed. Only Content reads it.
	Source string
}

// Content gives access to the torrent files.
type Content interface {
	// Hold keeps the torrent in the client for this session, whoever else
	// watches it; Release undoes it.
	Hold(userID int, hash, session string)
	Release(userID int, hash, session string)
	// Stat fails when the file is neither downloaded nor active.
	Stat(ctx context.Context, userID int, hash string, file int) (File, error)
	// Open opens the file stated is about. Its reads end with ctx.
	Open(ctx context.Context, userID int, hash string, file int, stated File) (io.ReadSeekCloser, error)
}

// Allowed answers whether the account may still play these files of hash on the device. An
// error means the answer could not be read, which is not a refusal.
type Allowed func(ctx context.Context, claims *auth.Claims, device int64, hash string, files []int) (bool, error)

// Config wires a Manager.
type Config struct {
	Client   *Client
	MediaURL string // http://<IPv4>:<port>, as the TV reaches it
	Content  Content
	Allowed  Allowed
	Timing   Timing
	// Moved saves the address where a registered TV was found; may be nil.
	Moved func(ctx context.Context, d Device, location string) error
}

// Manager owns the playback sessions: at most one per TV. Sessions live in
// memory only; a restart ends them.
type Manager struct {
	cfg  Config
	base context.Context // NOSONAR: go:S8242 — the manager's lifetime, which outlives any request; ends every call to a TV
	end  context.CancelFunc
	wg   sync.WaitGroup

	mu       sync.Mutex
	closing  bool
	sessions map[string]*session // by id, ended ones for Timing.Keep
	tokens   map[string]*session // by media token, live ones only
	slots    map[string]*session // by TV address, until the TV is quiet
}

// New returns a Manager; Close it on shutdown.
func New(cfg Config) *Manager {
	cfg.Timing = cfg.Timing.withDefaults()
	cfg.MediaURL = strings.TrimRight(cfg.MediaURL, "/")
	m := &Manager{cfg: cfg, sessions: map[string]*session{}, tokens: map[string]*session{}, slots: map[string]*session{}}
	m.base, m.end = context.WithCancel(context.Background())
	return m
}

// Request is what a user asked to play.
type Request struct {
	LookupDevice func(context.Context, int64) (Device, error) // reload the registration after reserving the TV
	Claims       *auth.Claims
	Device       Device
	Hash         string
	File         int
	Position     float64
	Subtitle     []byte // SRT, or nil
	Sidecar      *int   // the file of the torrent Subtitle is, if it is one
	// SubtitleCleared: the subtitle had cues, all dropped by the offset.
	SubtitleCleared bool
}

// files are those the account must still be allowed to play.
func (r Request) files() []int {
	if r.Sidecar == nil {
		return []int{r.File}
	}
	return []int{r.File, *r.Sidecar}
}

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (crypto/rand aborts the process instead)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Start reserves the TV and begins playing in the background.
func (m *Manager) Start(ctx context.Context, req Request) (View, error) {
	s := &session{
		m: m, id: randomID(12), token: randomID(32), req: req,
		commands: make(chan command, 1), requests: make(chan struct{}, maxRequests),
	}
	s.view = View{
		ID: s.id, DeviceID: req.Device.ID, Device: req.Device.Name, InfoHash: req.Hash, FileIndex: req.File,
		State: StateStarting, Position: req.Position,
	}
	if req.SubtitleCleared {
		s.view.Notice = NoticeSubtitleOffset
	}
	s.ctx, s.cancel = context.WithCancelCause(m.base)
	if err := m.reserve(s); err != nil {
		s.cancel(err)
		return View{}, err
	}
	m.cfg.Content.Hold(req.Claims.UserID, req.Hash, s.id)
	err := s.load(ctx)
	if err == nil {
		err = s.checkReservation(ctx)
	}
	m.mu.Lock()
	if err == nil && s.ctx.Err() != nil {
		err = ErrNoDevice
	}
	if err == nil {
		m.tokens[s.token] = s
	}
	m.mu.Unlock()
	if err != nil {
		s.cancel(err)
		m.cfg.Content.Release(req.Claims.UserID, req.Hash, s.id)
		m.forget(s)
		m.wg.Done()
		return View{}, err
	}
	go m.run(s)
	return s.snapshot(), nil
}

// EndDevice cannot cancel a request still preparing subtitles. Once reserved,
// check the registration again before publishing a token or commanding the TV.
func (s *session) checkReservation(ctx context.Context) error {
	r := s.req
	if r.LookupDevice != nil {
		d, err := r.LookupDevice(ctx, r.Device.ID)
		if err != nil {
			return err
		}
		if d.ID != r.Device.ID || d.Host != r.Device.Host || d.UDN != r.Device.UDN || d.Location != r.Device.Location {
			return ErrNoDevice
		}
	}
	ok, err := s.m.cfg.Allowed(ctx, r.Claims, r.Device.ID, r.Hash, r.files())
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

// reserve takes the TV and drops what ended long ago.
func (m *Manager) reserve(s *session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return ErrClosed
	}
	if m.slots[s.req.Device.Host] != nil {
		return ErrBusy
	}
	for id, old := range m.sessions {
		if old.endedBefore(time.Now().Add(-m.cfg.Timing.Keep)) {
			delete(m.sessions, id)
		}
	}
	m.slots[s.req.Device.Host], m.sessions[s.id] = s, s
	m.wg.Add(1)
	return nil
}

func (m *Manager) forget(s *session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, s.id)
	delete(m.slots, s.req.Device.Host)
}

// run drives one session from its first command until the TV is free again.
func (m *Manager) run(s *session) {
	defer m.wg.Done()
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		s.watchPermission()
	}()
	err := s.play()
	s.cancel(err) // no-op when something else ended it first
	reason := context.Cause(s.ctx)
	<-watched
	m.mu.Lock()
	delete(m.tokens, s.token)
	m.mu.Unlock()
	s.finish(reason)
	m.cfg.Content.Release(s.req.Claims.UserID, s.req.Hash, s.id)
	slog.Info("cast: session ended", "device", s.req.Device.ID, "reason", s.snapshot().Reason)
	s.settle()
	m.mu.Lock()
	delete(m.slots, s.req.Device.Host)
	m.mu.Unlock()
}

// find returns a session its owner (or an admin) may touch.
func (m *Manager) find(id string, claims *auth.Claims) (*session, error) {
	m.mu.Lock()
	s := m.sessions[id]
	m.mu.Unlock()
	if s == nil || claims == nil || (s.req.Claims.UserID != claims.UserID && !claims.InteractiveAdmin()) {
		return nil, ErrNoSession
	}
	return s, nil
}

// Get returns one session.
func (m *Manager) Get(id string, claims *auth.Claims) (View, error) {
	s, err := m.find(id, claims)
	if err != nil {
		return View{}, err
	}
	return s.snapshot(), nil
}

// Stop ends a session; the TV is told right after.
func (m *Manager) Stop(id string, claims *auth.Claims) error {
	s, err := m.find(id, claims)
	if err != nil {
		return err
	}
	s.cancel(errByUser)
	return nil
}

// Command queues pause, resume or seek for the session's own goroutine.
func (m *Manager) Command(id string, claims *auth.Claims, action string, position float64) error {
	s, err := m.find(id, claims)
	if err != nil {
		return err
	}
	if s.ctx.Err() != nil {
		return ErrNoSession
	}
	switch action {
	case ActionPause, ActionResume, ActionSeek:
	default:
		return ErrBadCommand
	}
	select {
	case s.commands <- command{action: action, position: position}:
		return nil
	default:
		return ErrPendingOrder
	}
}

// Busy reports whether a TV is taken (also while an ended session waits for it
// to be quiet) and, to its owner or an admin, the session playing on it.
func (m *Manager) Busy(host string, claims *auth.Claims) (busy bool, playing *View, mine bool) {
	m.mu.Lock()
	s := m.slots[host]
	m.mu.Unlock()
	if s == nil {
		return false, nil, false
	}
	v := s.snapshot()
	mine = s.req.Claims.UserID == claims.UserID
	if v.State == StateEnded || !mine && !claims.InteractiveAdmin() {
		return true, nil, false
	}
	return true, &v, mine
}

// EndDevice ends whatever plays on a TV whose registration changed or left.
func (m *Manager) EndDevice(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.slots {
		if s.req.Device.ID == id {
			s.cancel(errRevoked)
		}
	}
}

// Redirect sends what is left to tell a TV to where it takes commands now: the
// same TV, found on another port while something plays or just ended on it. A
// registration may have passed to another TV since the session began: that one
// is never commanded for it.
func (m *Manager) Redirect(d Device, control string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.slots {
		if on := s.req.Device; on.ID == d.ID && on.Host == d.Host && on.UDN == d.UDN {
			s.redirect(control)
		}
	}
}

// closeWait bounds how long Close waits for the TVs to be told to stop.
const closeWait = 3 * time.Second

// Close ends every session, telling the TVs to stop for a short while.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closing = true
	for _, s := range m.slots {
		s.cancel(errShutdown)
	}
	m.mu.Unlock()
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(closeWait):
	}
	m.end()
	<-done
}

func (m *Manager) isClosing() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closing
}
