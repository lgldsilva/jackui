package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/local"
)

// DefaultTTL bounds how long a node keeps a cached decision after a change made
// on ANOTHER node (same-node changes invalidate at once). Revocation latency
// across nodes is therefore at most this long.
const DefaultTTL = 5 * time.Second

// State is the global policy switch and its change counter.
type State struct {
	Active  bool  `json:"active"`
	Version int64 `json:"version"`
}

type subjectEntry struct {
	subject Subject
	version int64 // per-account exceptions version
	policy  int64 // State.Version the entry was read under
	at      time.Time
}

// Service is the central decision point. Exported fields keep the folder-rule
// helpers (folder.go) usable on the same instance.
type Service struct {
	DB          *sql.DB
	Browser     *local.Browser
	DownloadDir string
	RemoteFS    func(abs string) bool // nil: every mount is a local disk
	// RelayLocal (edge only) reports that the primary answers this local
	// request, and so applies the policy to it; nil: this node always does.
	RelayLocal func(*gin.Context) bool
	// MountKey (edge only) is the primary's folder-rule key of a mount.
	MountKey func(mount string) (string, bool)
	TTL      time.Duration
	now      func() time.Time

	mu       sync.Mutex
	state    State
	stateAt  time.Time
	stateOK  bool
	subjects map[int]subjectEntry
	// gen moves on every Invalidate: a read that started before a local change
	// must not store its (older) result after it.
	gen uint64
}

// New wires the service; browser may be nil until folder rules are used.
func New(db *sql.DB, browser *local.Browser) *Service {
	return &Service{DB: db, Browser: browser, TTL: DefaultTTL, now: time.Now, subjects: map[int]subjectEntry{}}
}

// ErrUnavailable means the policy could not be read and no previous value is
// known: callers fail closed.
var ErrUnavailable = errors.New("access policy unavailable")

// staleFor bounds how long a failed refresh may keep serving the last value.
const staleFactor = 3

// State returns the cached policy switch, refreshing it after TTL. A failed
// refresh keeps serving the last value for at most staleFactor×TTL (so a node
// that can't read the policy never keeps the old rules indefinitely); past
// that, or with no value at all, it fails closed.
func (s *Service) State(ctx context.Context) (State, error) {
	s.mu.Lock()
	if s.stateOK && s.now().Sub(s.stateAt) < s.TTL {
		st := s.state
		s.mu.Unlock()
		return st, nil
	}
	gen := s.gen
	s.mu.Unlock()
	st, err := readState(ctx, s.DB)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && gen != s.gen {
		return st, nil // a local change landed meanwhile: use, don't cache
	}
	if err != nil {
		if s.stateOK && s.now().Sub(s.stateAt) < staleFactor*s.TTL {
			return s.state, nil
		}
		return State{}, ErrUnavailable
	}
	if s.stateOK && st.Version != s.state.Version {
		s.subjects = map[int]subjectEntry{}
	}
	s.state, s.stateAt, s.stateOK = st, s.now(), true
	return st, nil
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// readState treats a missing row exactly like the row 0037 seeds (inactive,
// version 1), so a preview read before lockPolicy's upsert keeps its digest.
func readState(ctx context.Context, q querier) (State, error) {
	var st State
	err := q.QueryRowContext(ctx, `SELECT active, version FROM access_policy WHERE id = 1`).Scan(&st.Active, &st.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return State{Version: 1}, nil
	}
	return st, err
}

// Invalidate drops every cached decision (after a local change).
func (s *Service) Invalidate() {
	s.mu.Lock()
	s.stateOK = false
	s.subjects = map[int]subjectEntry{}
	s.gen++
	s.mu.Unlock()
}

// subject reads the caller's profile, status and exceptions from the database
// (never from the token: a role change or suspension must bite before expiry).
func (s *Service) subject(ctx context.Context, uid int, st State) (subjectEntry, error) {
	s.mu.Lock()
	e, ok := s.subjects[uid]
	gen := s.gen
	s.mu.Unlock()
	if ok && e.policy == st.Version && s.now().Sub(e.at) < s.TTL {
		return e, nil
	}
	e, err := loadSubject(ctx, s.DB, uid)
	if err != nil {
		return e, err
	}
	e.policy, e.at = st.Version, s.now()
	s.mu.Lock()
	if gen == s.gen {
		s.subjects[uid] = e
	}
	s.mu.Unlock()
	return e, nil
}

func loadSubject(ctx context.Context, q querier, uid int) (subjectEntry, error) {
	var e subjectEntry
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT u.role, u.status, COALESCE(p.overrides, '{}'::jsonb), COALESCE(p.version, 0)
		FROM users u LEFT JOIN user_permissions p ON p.user_id = u.id WHERE u.id = $1`, uid).
		Scan(&e.subject.Role, &e.subject.Status, &raw, &e.version)
	if errors.Is(err, sql.ErrNoRows) {
		e.subject.Status = "missing" // deleted account: nothing is allowed
		return e, nil
	}
	if err != nil {
		return e, err
	}
	return e, decodeOverrides(raw, &e.subject.Overrides)
}

func decodeOverrides(raw []byte, out *map[string]bool) error {
	m := map[string]bool{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	*out, _ = CleanOverrides(m)
	return nil
}

// Decision is the outcome for one caller.
type Decision struct {
	Permissions map[string]bool
	State       State
	// Role is the profile in force: the database role, lowered to user when the
	// admin operation is not allowed. Empty for an account that may do nothing.
	Role auth.Role
}

// Decide returns the caller's effective permissions under the current state.
func (s *Service) Decide(ctx context.Context, claims *auth.Claims) (Decision, error) {
	st, err := s.State(ctx)
	if err != nil {
		return Decision{Permissions: permissionsNone(), State: st}, err
	}
	e, err := s.subject(ctx, claims.UserID, st)
	if err != nil {
		return Decision{Permissions: permissionsNone(), State: st}, ErrUnavailable
	}
	sub := e.subject
	sub.Device = claims.AMR == auth.AMRDevice
	d := Decision{Permissions: Effective(sub, st.Active), State: st}
	// Role follows the account being active, not any one operation: blocking
	// play must never lock someone out of their own security pages.
	switch {
	case !isActive(sub.Status):
		d.Role = ""
	case d.Permissions[Admin]:
		d.Role = auth.RoleAdmin
	case sub.Role == auth.RoleAdmin:
		d.Role = auth.RoleUser
	default:
		d.Role = sub.Role
	}
	return d, nil
}
