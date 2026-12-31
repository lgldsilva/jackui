package handlers

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lgldsilva/jackui/internal/auth"
	"modernc.org/sqlite"
)

// SQLite exercises real rollback without PostgreSQL. It cannot test row locks.
type authTestDB struct {
	standby bool
	observe func(string)
}
type authTestConn struct {
	driver.Conn
	db *authTestDB
}

func (d *authTestDB) Driver() driver.Driver { return &sqlite.Driver{} }
func (d *authTestDB) Connect(context.Context) (driver.Conn, error) {
	c, err := d.Driver().Open(":memory:")
	return authTestConn{c, d}, err
}

// A canceled transaction otherwise discards the only connection, taking
// the entire in-memory fixture with it even after SQLite rolls back.
func (c authTestConn) ResetSession(context.Context) error { return nil }
func (c authTestConn) IsValid() bool                      { return true }

func (c authTestConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if c.db.observe != nil {
		c.db.observe(q)
	}
	if c.db.standby && strings.HasSuffix(q, " FOR UPDATE") {
		return nil, &pgconn.PgError{Code: "25006"}
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, strings.TrimSuffix(q, " FOR UPDATE"), args)
}

func (c authTestConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if c.db.standby {
		return nil, &pgconn.PgError{Code: "25006"}
	}
	res, err := c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
	if c.db.observe != nil {
		c.db.observe(q)
	}
	return res, err
}

func authSQL(t *testing.T, db *sql.DB, query string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
}

func localAuthDB(t *testing.T, d *authTestDB) (*auth.Store, *sql.DB) {
	t.Helper()
	db := sql.OpenDB(d)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	authSQL(t, db, `CREATE TABLE users(id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT, role TEXT, email TEXT DEFAULT '',
        status TEXT DEFAULT 'active', email_verified INTEGER DEFAULT 1, totp_enabled INTEGER DEFAULT 0, ntfy_topic TEXT DEFAULT '',
        created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
    CREATE TABLE refresh_tokens(token_hash TEXT PRIMARY KEY,user_id INTEGER,expires_at TIMESTAMP,remember_me INTEGER,
        user_agent TEXT,ip TEXT,consumed_at TIMESTAMP,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
    CREATE TABLE auth_tokens(token_hash TEXT PRIMARY KEY,user_id INTEGER,email TEXT,purpose TEXT,expires_at TIMESTAMP,used_at TIMESTAMP);
    CREATE TABLE device_keys(user_id INTEGER, revoked_at TIMESTAMP);
    INSERT INTO device_keys(user_id) VALUES(1);`)
	store, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateUser(t.Context(), "alice", "oldpass1", auth.RoleUser); err != nil {
		t.Fatal(err)
	}
	return store, db
}

func seedLocalRefresh(t *testing.T, store *auth.Store) string {
	t.Helper()
	token, err := store.CreateRefreshToken(t.Context(), 1, auth.SessionOptions{TTL: time.Hour, Remember: true, UserAgent: "ua", IP: "ip"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestResetKeepsLinkOnFailure(t *testing.T) {
	for name, statement := range map[string]string{
		"bcrypt":   "",
		"password": "UPDATE OF password_hash ON users",
		"sessions": "DELETE ON refresh_tokens",
		"devices":  "UPDATE ON device_keys",
	} {
		t.Run(name, func(t *testing.T) {
			checkResetRollback(t, statement)
		})
	}
}

func checkResetRollback(t *testing.T, statement string) {
	store, db := localAuthDB(t, &authTestDB{})
	seedLocalRefresh(t, store)
	token, err := store.CreateToken(t.Context(), auth.TokenResetPassword, 1, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	reset := func(password string) int {
		body := `{"token":"` + token + `","password":"` + password + `"}`
		return postFlowJSON(t, Reset(store), "/api/auth/reset", body).Code
	}
	valid := strings.Repeat("á", 36)
	if statement == "" {
		if got := reset(valid + "x"); got != 400 {
			t.Errorf("73 bytes: status = %d, want 400", got)
		}
	} else {
		authSQL(t, db, "CREATE TRIGGER fail BEFORE "+statement+" BEGIN SELECT RAISE(ABORT,'offline'); END")
		if got := reset(valid); got != 500 {
			t.Errorf("write failure: status = %d, want 500", got)
		}
		authSQL(t, db, "DROP TRIGGER fail")
	}
	assertPasswordIs(t, store, "alice", "oldpass1")
	assertSessionCount(t, store, 1, 1)
	if got := reset(valid); got != 200 {
		t.Fatalf("same link retry = %d, want 200", got)
	}
	assertPasswordIs(t, store, "alice", valid)
	assertSessionCount(t, store, 1, 0)
	var revoked bool
	if err := db.QueryRowContext(t.Context(), "SELECT revoked_at IS NOT NULL FROM device_keys").Scan(&revoked); err != nil || !revoked {
		t.Fatal("device still active")
	}
	if got := reset(valid); got != http.StatusBadRequest {
		t.Errorf("spent link = %d, want 400", got)
	}
}

func TestRefreshInsertRollback(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	token := seedLocalRefresh(t, store)
	authSQL(t, db, "CREATE TRIGGER fail BEFORE INSERT ON refresh_tokens BEGIN SELECT RAISE(ABORT,'offline'); END")
	w := postRefresh(t, store, testTM(), token)
	if w.Code != 503 || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "offline") {
		t.Errorf("failed refresh = %d, want sanitized 503 without cookie", w.Code)
	}
	_, _, outcome, err := store.PeekRefreshToken(t.Context(), token, 0)
	if err != nil || outcome != auth.RefreshRotated {
		t.Errorf("after failed insert: outcome = %v, want unconsumed", outcome)
	}
	authSQL(t, db, "DROP TRIGGER fail")
	if got := postRefresh(t, store, testTM(), token).Code; got != 200 {
		t.Errorf("retry = %d", got)
	}
	assertSessionCount(t, store, 1, 1)
}

func TestRefreshGraceReuseAndStandby(t *testing.T) {
	d := &authTestDB{}
	store, db := localAuthDB(t, d)
	token := seedLocalRefresh(t, store)
	tm := testTM()
	for _, standby := range []bool{true, false, true, false} {
		d.standby = standby
		w := postRefresh(t, store, tm, token)
		var resp tokenResp
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Refresh == "" || resp.Access == "" || (resp.Refresh == token) != standby {
			t.Fatalf("standby=%v: unexpected pair, status %d", standby, w.Code)
		}
	}
	assertSessionCount(t, store, 1, 2)
	authSQL(t, db, "UPDATE refresh_tokens SET consumed_at = datetime('now','-1 minute') WHERE consumed_at IS NOT NULL")
	for _, standby := range []bool{true, false} {
		d.standby = standby
		if w := postRefresh(t, store, tm, token); w.Code != 401 || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("reuse status %d", w.Code)
		}
	}
	assertSessionCount(t, store, 1, 0)
}

func TestLoginDatabaseFailureDoesNotCount(t *testing.T) {
	for name, setup := range map[string]string{
		"password":     "DROP TABLE users",
		"invalid_hash": "UPDATE users SET password_hash = 'malformed'",
		"mfa":          "UPDATE users SET totp_enabled = 1",
		"backup":       "UPDATE users SET totp_enabled = 1; ALTER TABLE users ADD COLUMN totp_secret TEXT DEFAULT ''",
		"issue":        "DROP TABLE refresh_tokens",
	} {
		t.Run(name, func(t *testing.T) {
			store, db := localAuthDB(t, &authTestDB{})
			authSQL(t, db, setup)
			guard := auth.NewLockout(2, time.Minute)
			guard.Fail("alice")
			w := postFlowJSON(t, Login(store, testTM(), guard), "/api/auth/login", `{"username":"alice","password":"oldpass1","totp":"invalid"}`)
			if w.Code != 503 || strings.Contains(w.Body.String(), "SQL") {
				t.Errorf("status = %d, want generic 503", w.Code)
			}
			if locked, _ := guard.Locked("alice"); locked {
				t.Error("database failure locked account")
			}
			guard.Fail("alice")
			if locked, _ := guard.Locked("alice"); !locked {
				t.Error("database failure erased prior attempt")
			}
		})
	}
}

func TestLoginInvalidCredentialsUniform(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	authSQL(t, db, "INSERT INTO users(id,username,password_hash,role,status) VALUES(0,'','','guest','disabled')")
	guard := auth.NewLockout(1, time.Minute)
	var response string
	for _, name := range []string{"alice", "unknown", ""} {
		w := callGone(Login(store, testTM(), guard), http.MethodPost, "/api/auth/login", `{"username":"`+name+`","password":"wrong"}`, nil, nil)
		if locked, _ := guard.Locked(name); !locked || w.Code != 401 {
			t.Fatal("bad credentials must count even after disconnect")
		}
		if response != "" && w.Body.String() != response {
			t.Fatal("login revealed account existence")
		}
		response = w.Body.String()
	}
}

func TestAccountDatabaseFailure(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	for _, status := range []int{401, 503} {
		if status == 503 {
			authSQL(t, db, "DROP TABLE users")
		}
		for path, h := range map[string]gin.HandlerFunc{"me": Me(store), "media-token": MediaToken(store, testTM())} {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			method := http.MethodGet
			if path == "media-token" {
				method = http.MethodPost
			}
			c.Request = httptest.NewRequest(method, "/api/auth/"+path, nil)
			setAuth(c, 2, false)
			h(c)
			if w.Code != status || strings.Contains(w.Body.String(), "SQL") {
				t.Errorf("%s: status = %d, want %d without driver details", path, w.Code, status)
			}
		}
	}
}

func TestLoginAndRefreshCookieAfterRecovery(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	tm := testTM()
	guard := auth.NewLockout(1, time.Minute)
	login := func() *httptest.ResponseRecorder {
		return postFlowJSON(t, Login(store, tm, guard), "/api/auth/login", `{"username":"alice","password":"oldpass1","remember":true}`)
	}
	authSQL(t, db, "ALTER TABLE users RENAME TO unavailable")
	if w := login(); w.Code != 503 || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("login did not fail closed")
	}
	authSQL(t, db, "ALTER TABLE unavailable RENAME TO users")
	w := login()
	token := cookieValue(w.Header().Get("Set-Cookie"))
	if w.Code != 200 || token == "" {
		t.Fatal("login failed after recovery")
	}
	w = postFlowJSON(t, Refresh(store, tm), "/api/auth/refresh", `{"refresh":"`+token+`"}`)
	var resp tokenResp
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &resp) != nil {
		t.Fatal("failed to refresh")
	}
	if _, err := tm.ParseAccess(resp.Access); err != nil {
		t.Fatal("invalid access token")
	}
	cookie := w.Header().Get("Set-Cookie")
	if resp.Refresh == "" || resp.Refresh == token || cookieValue(cookie) != resp.Refresh || cookieAttr(cookie, "HttpOnly") == "" || cookieAttr(cookie, "Max-Age") != "2592000" {
		t.Fatal("remembered refresh cookie was not rotated safely")
	}
	authSQL(t, db, "UPDATE users SET status = 'disabled'")
	if got := postRefresh(t, store, tm, resp.Refresh).Code; got != 403 {
		t.Fatalf("disabled account = %d", got)
	}
	assertSessionCount(t, store, 1, 0)
}
