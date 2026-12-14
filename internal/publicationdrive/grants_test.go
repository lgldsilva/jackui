package publicationdrive

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func insertUser(t *testing.T, db *sql.DB, name, role, status string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(), `INSERT INTO users (username, password_hash, role, status) VALUES ($1, 'x', $2, $3) RETURNING id`,
		name, role, status).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func grant(t *testing.T, db *sql.DB, user int64, account, logical string) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1,$2,$3)`,
		user, account, logical); err != nil {
		t.Fatal(err)
	}
}

func bindOf(user int64, account, logical string) publicationintent.Authorization {
	return publicationintent.Authorization{PrincipalID: user, AccountID: account, DestinationID: logical}
}

// fakeClock is a settable clock for the cache.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newTestAuthorizer(t *testing.T, db *sql.DB) (*SQLAuthorizer, *fakeClock) {
	t.Helper()
	a, err := NewSQLAuthorizer(db, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: time.Unix(1_700_000_000, 0)}
	a.now = clock.Now
	return a, clock
}

// Only an active user or admin holding a grant for an enabled destination
// is authorized; every other combination is refused with ErrNotGranted.
func TestSQLAuthorizerRequiresAGrantAnActiveUserAndAnEnabledDestination(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, "acct", "library", "folder-1", "", true)
	insertDestination(t, db, "acct", "other", "folder-2", "", true)
	insertDestination(t, db, "acct", "off", "folder-3", "", false)
	user := insertUser(t, db, "alice", "user", "active")
	admin := insertUser(t, db, "root-admin", "admin", "active")
	guest := insertUser(t, db, "gina", "guest", "active")
	disabled := insertUser(t, db, "dan", "user", "disabled")
	pending := insertUser(t, db, "pat", "user", "pending")
	for _, u := range []int64{user, admin, guest, disabled, pending, 0} {
		grant(t, db, u, "acct", "library")
	}
	grant(t, db, user, "acct", "off")

	a, _ := newTestAuthorizer(t, db)
	ctx := context.Background()
	for name, b := range map[string]publicationintent.Authorization{
		"user":  bindOf(user, "acct", "library"),
		"admin": bindOf(admin, "acct", "library"),
	} {
		if err := a.Authorize(ctx, b); err != nil {
			t.Fatalf("%s: %v, want authorized", name, err)
		}
	}
	for name, b := range map[string]publicationintent.Authorization{
		"guest":                bindOf(guest, "acct", "library"),
		"disabled user":        bindOf(disabled, "acct", "library"),
		"pending user":         bindOf(pending, "acct", "library"),
		"anonymous user 0":     bindOf(0, "acct", "library"),
		"no grant there":       bindOf(user, "acct", "other"),
		"disabled destination": bindOf(user, "acct", "off"),
		"other account":        bindOf(user, "acct-2", "library"),
		"unknown user":         bindOf(999_999, "acct", "library"),
	} {
		if err := a.Authorize(ctx, b); !errors.Is(err, ErrNotGranted) {
			t.Fatalf("%s: err=%v, want ErrNotGranted", name, err)
		}
	}
}

func TestSQLAuthorizerRefusesInvalidArguments(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	if _, err := NewSQLAuthorizer(nil, time.Second); err == nil {
		t.Fatal("nil db accepted")
	}
	if _, err := NewSQLAuthorizer(db, -time.Second); err == nil {
		t.Fatal("negative ttl accepted")
	}
	// A revocation must not wait longer than MaxAuthorizerTTL.
	if _, err := NewSQLAuthorizer(db, MaxAuthorizerTTL+time.Second); err == nil {
		t.Fatal("a ttl past MaxAuthorizerTTL accepted")
	}
	if _, err := NewSQLAuthorizer(db, MaxAuthorizerTTL); err != nil {
		t.Fatalf("MaxAuthorizerTTL refused: %v", err)
	}
	a, _ := newTestAuthorizer(t, db)
	for name, b := range map[string]publicationintent.Authorization{
		"negative user": bindOf(-1, "acct", "library"),
		"no account":    bindOf(1, " ", "library"),
		"no logical":    bindOf(1, "acct", ""),
	} {
		if err := a.Authorize(context.Background(), b); !errors.Is(err, ErrNotGranted) {
			t.Fatalf("%s: err=%v, want ErrNotGranted", name, err)
		}
	}
	//nolint:staticcheck // a nil context is the invalid argument under test
	if err := a.Authorize(nil, bindOf(1, "acct", "library")); err == nil {
		t.Fatal("nil ctx accepted")
	}
	if err := (*SQLAuthorizer)(nil).Authorize(context.Background(), bindOf(1, "acct", "library")); err == nil {
		t.Fatal("nil authorizer accepted")
	}
}

// A positive answer is reused for the TTL (Authorize runs on every body
// read); a revocation therefore takes effect within it. A refusal is never
// cached: a new grant takes effect at once.
func TestSQLAuthorizerCachesOnlyGrantsAndOnlyForTheTTL(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, "acct", "library", "folder-1", "", true)
	user := insertUser(t, db, "alice", "user", "active")
	a, clock := newTestAuthorizer(t, db)
	ctx := context.Background()
	b := bindOf(user, "acct", "library")

	if err := a.Authorize(ctx, b); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("before the grant: %v", err)
	}
	grant(t, db, user, "acct", "library")
	if err := a.Authorize(ctx, b); err != nil {
		t.Fatalf("right after the grant: %v, want no cached refusal", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE users SET status='disabled' WHERE id=$1`, user); err != nil {
		t.Fatal(err)
	}
	clock.advance(4 * time.Second)
	if err := a.Authorize(ctx, b); err != nil {
		t.Fatalf("inside the TTL: %v, want the cached grant", err)
	}
	clock.advance(2 * time.Second)
	if err := a.Authorize(ctx, b); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("past the TTL: %v, want the revocation seen", err)
	}
	// Zero TTL: every call asks the database.
	nocache, err := NewSQLAuthorizer(db, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE users SET status='active' WHERE id=$1`, user); err != nil {
		t.Fatal(err)
	}
	if err := nocache.Authorize(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM publication_drive_grants WHERE user_id=$1`, user); err != nil {
		t.Fatal(err)
	}
	if err := nocache.Authorize(ctx, b); !errors.Is(err, ErrNotGranted) {
		t.Fatalf("zero TTL after revoke: %v", err)
	}
}

// The cache never grows past its bound, whatever the number of bindings.
func TestSQLAuthorizerCacheIsBounded(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, "acct", "library", "folder-1", "", true)
	a, _ := newTestAuthorizer(t, db)
	a.maxEntries = 3
	for i := range 5 {
		u := insertUser(t, db, "user-"+string(rune('a'+i)), "user", "active")
		grant(t, db, u, "acct", "library")
		if err := a.Authorize(context.Background(), bindOf(u, "acct", "library")); err != nil {
			t.Fatal(err)
		}
		if n := a.cached(); n > 3 {
			t.Fatalf("cache holds %d entries, bound 3", n)
		}
	}
}

// A database failure is returned as such (not as a refusal) and never cached.
func TestSQLAuthorizerReturnsADatabaseFailure(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	a, _ := newTestAuthorizer(t, db)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := a.Authorize(ctx, bindOf(1, "acct", "library"))
	if err == nil || errors.Is(err, ErrNotGranted) || errors.Is(err, publicationintent.ErrAuthorizationRefused) {
		t.Fatalf("err=%v, want the database error, not a refusal", err)
	}
}

// A refusal is publicationintent's definitive refusal class, so the
// Executor's callers can tell it from a database failure (which is not).
func TestNotGrantedIsAnAuthorizationRefusal(t *testing.T) {
	if !errors.Is(ErrNotGranted, publicationintent.ErrAuthorizationRefused) {
		t.Fatalf("ErrNotGranted=%v, want it classified as publicationintent.ErrAuthorizationRefused", ErrNotGranted)
	}
}

// The provider's pre-mutation re-check keeps the authorizer's error in the
// chain next to ErrUnauthorized: a refusal stays a refusal.
func TestAuthorizeEffectKeepsTheRefusalClass(t *testing.T) {
	ctx := publicationintent.WithEffectAuthorization(context.Background(), func(context.Context) error { return ErrNotGranted })
	err := (&Provider{}).authorizeEffect(ctx)
	if !errors.Is(err, publicationintent.ErrUnauthorized) || !errors.Is(err, ErrNotGranted) {
		t.Fatalf("err=%v, want ErrUnauthorized AND ErrNotGranted in the chain", err)
	}
}

// Deleting the user or the destination removes the grant.
func TestGrantsCascadeFromUsersAndDestinations(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	ctx := context.Background()
	insertDestination(t, db, "acct", "library", "folder-1", "", true)
	insertDestination(t, db, "acct", "other", "folder-2", "", true)
	u1 := insertUser(t, db, "alice", "user", "active")
	u2 := insertUser(t, db, "bob", "user", "active")
	grant(t, db, u1, "acct", "library")
	grant(t, db, u2, "acct", "other")
	if _, err := db.ExecContext(ctx, `INSERT INTO publication_drive_grants (user_id, account_id, logical_id) VALUES ($1,'acct','missing')`, u1); err == nil {
		t.Fatal("a grant for an unknown destination was accepted")
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM users WHERE id=$1`, u1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM publication_drive_destinations WHERE logical_id='other'`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM publication_drive_grants`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("grants left=%d, want both cascaded away", n)
	}
}

// A grant says where an account may publish; the access policy says whether
// it may publish at all. The queue asks both, every time the grant is read.
func TestSQLAuthorizerAsksTheAccessPolicy(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	insertDestination(t, db, "acct", "library", "folder-1", "", true)
	user := insertUser(t, db, "alice", "user", "active")
	stranger := insertUser(t, db, "bob", "user", "active")
	grant(t, db, user, "acct", "library")
	a, clock := newTestAuthorizer(t, db)
	allowed, policyErr, asked := true, error(nil), 0
	a.Policy = func(_ context.Context, principal int64) (bool, error) {
		if asked++; principal != user {
			t.Errorf("the policy was asked about %d, want the granted principal only", principal)
		}
		return allowed, policyErr
	}
	ctx, bind := context.Background(), bindOf(user, "acct", "library")

	if err := a.Authorize(ctx, bindOf(stranger, "acct", "library")); !errors.Is(err, ErrNotGranted) || asked != 0 {
		t.Fatalf("no grant: err %v, policy asked %d times; the policy never widens a grant", err, asked)
	}
	if err := a.Authorize(ctx, bind); err != nil || asked != 1 {
		t.Fatalf("granted and allowed: %v (asked %d)", err, asked)
	}
	allowed = false
	if err := a.Authorize(ctx, bind); err != nil || asked != 1 {
		t.Fatalf("inside the ttl the cached answer stands: %v (asked %d)", err, asked)
	}
	clock.advance(6 * time.Second)
	if err := a.Authorize(ctx, bind); !errors.Is(err, ErrNotGranted) || !errors.Is(err, publicationintent.ErrAuthorizationRefused) {
		t.Fatalf("permission taken away: err %v, want ErrNotGranted", err)
	}
	if a.cached() != 0 {
		t.Fatal("a refusal was cached")
	}
	allowed, policyErr = true, errors.New("database away")
	if err := a.Authorize(ctx, bind); err == nil || errors.Is(err, publicationintent.ErrAuthorizationRefused) || a.cached() != 0 {
		t.Fatalf("a policy that could not answer is an outage, not a refusal and not a grant: %v", err)
	}
	policyErr = nil
	if err := a.Authorize(ctx, bind); err != nil {
		t.Fatalf("permission restored: %v", err)
	}
}
