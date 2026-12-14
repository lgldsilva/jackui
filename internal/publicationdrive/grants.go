package publicationdrive

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// ErrNotGranted: the principal may not publish to this destination (no
// grant, a user that is not active, a guest, or a disabled or unknown
// destination). It is a publicationintent.ErrAuthorizationRefused, so the
// Executor's callers can tell it from a database failure.
var ErrNotGranted = fmt.Errorf("publicationdrive: principal not granted this destination (%w)", publicationintent.ErrAuthorizationRefused)

// MaxAuthorizerTTL bounds how long a revocation may wait for a cached
// grant to expire.
const MaxAuthorizerTTL = time.Minute

// defaultMaxCached bounds the positive cache of an SQLAuthorizer.
const defaultMaxCached = 1024

// SQLAuthorizer is the production publicationintent.Authorizer over
// publication_drive_grants (migration 0025): a principal may publish to
// (account, logical destination) only with a grant row, as an ACTIVE user
// of role user or admin (guest and the anonymous user 0 never publish), to
// a destination that is enabled.
//
// The Executor rechecks authorization on every body read, so a grant is
// cached for ttl: a revocation (grant deleted, user disabled or demoted,
// destination disabled) takes effect within ttl, in-flight uploads
// included. A refusal or a database failure is never cached. Safe for
// concurrent use.
type SQLAuthorizer struct {
	// Policy, when set, is asked whether a GRANTED principal may publish at
	// all right now (the access policy's "drive" permission). It is read with
	// the grant, so its answer is cached and revoked on the same terms; false
	// is ErrNotGranted and an error is an outage. Set it before first use.
	Policy func(ctx context.Context, principalID int64) (bool, error)

	db  *sql.DB
	ttl time.Duration
	// now and maxEntries are test seams.
	now        func() time.Time
	maxEntries int

	mu    sync.Mutex
	cache map[publicationintent.Authorization]time.Time // grant → valid until
}

var _ publicationintent.Authorizer = (*SQLAuthorizer)(nil)

// NewSQLAuthorizer returns an authorizer over db that caches grants for
// ttl (0 disables the cache; at most MaxAuthorizerTTL).
func NewSQLAuthorizer(db *sql.DB, ttl time.Duration) (*SQLAuthorizer, error) {
	if db == nil || ttl < 0 || ttl > MaxAuthorizerTTL {
		return nil, fmt.Errorf("publicationdrive: authorizer needs a database and a ttl in [0, %s]", MaxAuthorizerTTL)
	}
	return &SQLAuthorizer{db: db, ttl: ttl, now: time.Now, maxEntries: defaultMaxCached,
		cache: map[publicationintent.Authorization]time.Time{}}, nil
}

// Authorize returns nil when bind is granted, ErrNotGranted when it is not,
// and any other error when the database could not answer.
func (a *SQLAuthorizer) Authorize(ctx context.Context, bind publicationintent.Authorization) error {
	if a == nil || a.db == nil || ctx == nil {
		return fmt.Errorf("publicationdrive: authorizer not configured")
	}
	if bind.PrincipalID <= 0 || strings.TrimSpace(bind.AccountID) == "" || strings.TrimSpace(bind.DestinationID) == "" {
		return ErrNotGranted
	}
	if a.hit(bind) {
		return nil
	}
	var one int
	err := a.db.QueryRowContext(ctx, `SELECT 1 FROM publication_drive_grants g
	 JOIN users u ON u.id = g.user_id
	 JOIN publication_drive_destinations d ON d.account_id = g.account_id AND d.logical_id = g.logical_id
	 WHERE g.user_id = $1 AND g.account_id = $2 AND g.logical_id = $3
	   AND u.status = 'active' AND u.role IN ('user', 'admin') AND d.enabled`,
		bind.PrincipalID, bind.AccountID, bind.DestinationID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotGranted
	}
	if err != nil {
		return err
	}
	if a.Policy != nil {
		allowed, err := a.Policy(ctx, bind.PrincipalID)
		if err != nil {
			return fmt.Errorf("publicationdrive: access policy: %w", err)
		}
		if !allowed {
			return ErrNotGranted
		}
	}
	a.store(bind)
	return nil
}

func (a *SQLAuthorizer) hit(bind publicationintent.Authorization) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	until, ok := a.cache[bind]
	if ok && a.now().Before(until) {
		return true
	}
	delete(a.cache, bind)
	return false
}

// store caches a grant. Past the bound, expired entries are dropped first;
// if the cache is still full, it is emptied (a cache miss only costs a
// query).
func (a *SQLAuthorizer) store(bind publicationintent.Authorization) {
	if a.ttl <= 0 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if len(a.cache) >= a.maxEntries {
		for k, until := range a.cache {
			if !now.Before(until) {
				delete(a.cache, k)
			}
		}
		if len(a.cache) >= a.maxEntries {
			clear(a.cache)
		}
	}
	a.cache[bind] = now.Add(a.ttl)
}

// cached reports the number of cached grants (tests).
func (a *SQLAuthorizer) cached() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.cache)
}
