package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
)

func localMFA(t *testing.T, store *auth.Store, db *sql.DB) string {
	t.Helper()
	authSQL(t, db, `ALTER TABLE users ADD COLUMN totp_secret TEXT DEFAULT '';
        CREATE TABLE mfa_backup_codes(code_hash TEXT PRIMARY KEY,user_id INTEGER, used_at TIMESTAMP);`)
	codes, err := store.EnableTOTPWithBackupCodes(t.Context(), 1, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	return codes[0]
}

func mfaRequest(t *testing.T, store *auth.Store, oauth bool, code string) (gin.HandlerFunc, string) {
	t.Helper()
	if !oauth {
		return Login(store, testTM(), auth.NewLockout(3, time.Minute)), `{"username":"alice","password":"oldpass1","totp":"` + code + `"}`
	}
	h := &GoogleOAuthHandlers{store: store, tm: testTM(), flow: auth.NewOAuthFlowStore()}
	pending, err := h.flow.SavePending(1, true)
	if err != nil {
		t.Fatal(err)
	}
	return h.Exchange(), `{"code":"` + pending + `","totp":"` + code + `"}`
}

func TestRecoveryRollback(t *testing.T) {
	for _, flow := range []string{"password", "oauth"} {
		for _, failure := range []string{"insert", "cancel"} {
			t.Run(flow+"/"+failure, func(t *testing.T) {
				checkRecoveryRollback(t, flow == "oauth", failure)
			})
		}
	}
}

func checkRecoveryRollback(t *testing.T, oauth bool, failure string) {
	d := &authTestDB{}
	store, db := localAuthDB(t, d)
	code := localMFA(t, store, db)
	login, body := mfaRequest(t, store, oauth, code)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if failure == "insert" {
		authSQL(t, db, "CREATE TRIGGER fail BEFORE INSERT ON refresh_tokens BEGIN SELECT RAISE(ABORT,'offline'); END")
	} else {
		d.observe = func(q string) {
			if strings.HasPrefix(q, "UPDATE mfa_backup_codes") {
				cancel()
			}
		}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(body))
	login(c)
	d.observe = nil
	if failure == "insert" {
		authSQL(t, db, "DROP TRIGGER fail")
	}
	if w.Code != 503 || w.Header().Get("Set-Cookie") != "" {
		t.Errorf("failed login = %d, want 503 without cookie", w.Code)
	}
	if store.CountBackupCodes(t.Context(), 1) != 1 {
		t.Error("failed login spent recovery code")
	}
	assertSessionCount(t, store, 1, 0)
	if got := postFlowJSON(t, login, "/", body).Code; got != 200 {
		t.Fatalf("retry = %d, want 200", got)
	}
	checkRecoveryReplay(t, store, !oauth, code)
}

func checkRecoveryReplay(t *testing.T, store *auth.Store, oauth bool, code string) {
	replay, replayBody := mfaRequest(t, store, oauth, code)
	if got := postFlowJSON(t, replay, "/", replayBody).Code; got != 401 {
		t.Errorf("replay = %d, want 401", got)
	}
	assertSessionCount(t, store, 1, 1)
}

func TestLoginGoneWithMFA(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	code := localMFA(t, store, db)
	login, body := mfaRequest(t, store, false, code)
	callGone(login, http.MethodPost, "/", body, nil, nil)
	if store.CountBackupCodes(t.Context(), 1) != 1 {
		t.Error("disconnect spent recovery code")
	}
	assertSessionCount(t, store, 1, 0)
	guard := auth.NewLockout(1, time.Minute)
	callGone(Login(store, testTM(), guard), http.MethodPost, "/", strings.Replace(body, code, "wrong", 1), nil, nil)
	if locked, _ := guard.Locked("alice"); !locked {
		t.Error("disconnect bypassed MFA lockout")
	}
}

func TestResetLocksOwnerFirst(t *testing.T) {
	d := &authTestDB{}
	store, _ := localAuthDB(t, d)
	token, err := store.CreateToken(t.Context(), auth.TokenResetPassword, 1, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	locked, spent := false, false
	d.observe = func(q string) {
		if strings.Contains(q, "FROM users") && strings.HasSuffix(q, " FOR UPDATE") {
			locked = true
		}
		if strings.HasPrefix(q, "UPDATE auth_tokens") {
			spent = true
			if !locked {
				t.Error("reset spent token before locking user")
			}
		}
	}
	if err := store.ResetPassword(t.Context(), token, "newpass1"); err != nil {
		t.Fatal(err)
	}
	if !spent {
		t.Error("reset never spent token")
	}
}

func TestRefreshReadFailure(t *testing.T) {
	for _, standby := range []bool{false, true} {
		d := &authTestDB{}
		store, db := localAuthDB(t, d)
		token := seedLocalRefresh(t, store)
		authSQL(t, db, "DROP TABLE users")
		d.standby = standby
		w := postRefresh(t, store, testTM(), token)
		if w.Code != 503 || w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "SQL") {
			t.Errorf("standby=%v: status %d, want sanitized 503 without cookie", standby, w.Code)
		}
	}
}

func TestOAuthConcurrentExchange(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	localMFA(t, store, db)
	codes, err := store.GenerateBackupCodes(t.Context(), 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	exchange, body := mfaRequest(t, store, true, codes[0])
	second := strings.Replace(body, codes[0], codes[1], 1)
	// Hold the only DB connection until both requests have tried to claim
	// the same exchange. They have different, individually valid factors.
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	results := make(chan int, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { results <- postLoginStatus(ctx, exchange, body) }()
	go func() { results <- postLoginStatus(ctx, exchange, second) }()
	select {
	case status := <-results:
		if status != 401 {
			t.Fatalf("concurrent exchange = %d", status)
		}
	case <-ctx.Done():
		t.Fatal("both exchanges proceeded to the database")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if got := <-results; got != 200 {
		t.Fatalf("first exchange = %d", got)
	}
	assertSessionCount(t, store, 1, 1)
}

func TestTOTPReplayAcrossLogins(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	localMFA(t, store, db)
	const secret = "JBSWY3DPEHPK3PXP"
	authSQL(t, db, "UPDATE users SET totp_secret = '"+secret+"'")
	code := totpCodeAt(secret, uint64(time.Now().Unix()/30))
	for _, oauth := range []bool{false, true} {
		login, body := mfaRequest(t, store, oauth, code)
		got := postFlowJSON(t, login, "/", body).Code
		if (!oauth && got != 200) || (oauth && got != 401) {
			t.Fatalf("oauth=%v: status %d", oauth, got)
		}
	}
	assertSessionCount(t, store, 1, 1)
}

func TestOAuthMFASharesLockout(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	recovery := localMFA(t, store, db)
	guard := auth.NewLockout(1, time.Minute)
	h := &GoogleOAuthHandlers{store: store, tm: testTM(), flow: auth.NewOAuthFlowStore(), Lockout: guard}
	pending, err := h.flow.SavePending(1, false)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"code":"` + pending + `","totp":"wrong"}`
	if got := postLoginStatus(t.Context(), h.Exchange(), body); got != 401 {
		t.Fatalf("wrong MFA = %d", got)
	}
	if got := postLoginStatus(t.Context(), h.Exchange(), strings.Replace(body, "wrong", recovery, 1)); got != 429 {
		t.Fatalf("blocked OAuth = %d", got)
	}
	if locked, _ := guard.Locked("alice"); !locked {
		t.Error("OAuth bypassed lockout")
	}
	if store.CountBackupCodes(t.Context(), 1) != 1 {
		t.Error("locked account spent code")
	}
}

func TestRegenerationLocksOwnerBeforeDeletingCodes(t *testing.T) {
	d := &authTestDB{}
	store, db := localAuthDB(t, d)
	localMFA(t, store, db)
	locked := false
	d.observe = func(q string) {
		if strings.Contains(q, "FROM users") && strings.HasSuffix(q, " FOR UPDATE") {
			locked = true
		}
		if strings.HasPrefix(q, "DELETE FROM mfa_backup_codes") && !locked {
			t.Error("regeneration deleted codes before locking user")
		}
	}
	if _, err := store.GenerateBackupCodes(t.Context(), 1, 1); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryLostRace(t *testing.T) {
	store, db := localAuthDB(t, &authTestDB{})
	code := localMFA(t, store, db)
	// Simulate losing the conditional UPDATE after a successful precheck.
	authSQL(t, db, "CREATE TRIGGER lost BEFORE UPDATE ON mfa_backup_codes BEGIN SELECT RAISE(IGNORE); END")
	login, body := mfaRequest(t, store, false, code)
	if got := postLoginStatus(t.Context(), login, body); got != 401 {
		t.Fatalf("lost race = %d, want 401", got)
	}
	assertSessionCount(t, store, 1, 0)
}

func TestResetRejectsInvalidLinksUniformly(t *testing.T) {
	store, _ := localAuthDB(t, &authTestDB{})
	reset := func(token string) *httptest.ResponseRecorder {
		return postFlowJSON(t, Reset(store), "/api/auth/reset", `{"token":"`+token+`","password":"newpass1"}`)
	}
	missing := reset("invalid")
	if missing.Code != 400 || !strings.Contains(missing.Body.String(), auth.ErrResetInvalid.Error()) {
		t.Fatal("invalid token response changed")
	}
	for _, tc := range []struct {
		purpose string
		id      int
		ttl     time.Duration
	}{
		{auth.TokenResetPassword, 1, -time.Hour},
		{auth.TokenVerifyEmail, 1, time.Hour},
		{auth.TokenResetPassword, 0, time.Hour},
	} {
		token, err := store.CreateToken(t.Context(), tc.purpose, tc.id, "", tc.ttl)
		if err != nil {
			t.Fatal(err)
		}
		w := reset(token)
		if w.Code != missing.Code || w.Body.String() != missing.Body.String() {
			t.Fatal("reset disclosed invalidity reason")
		}
	}
	assertPasswordIs(t, store, "alice", "oldpass1")
}
