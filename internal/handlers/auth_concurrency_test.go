package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
)

func postLoginStatus(ctx context.Context, h gin.HandlerFunc, body string) int {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(body))
	h(c)
	return w.Code
}

func TestRecoveryConcurrentLogins(t *testing.T) {
	for _, backend := range []string{"sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			if backend == "sqlite" {
				store, db := localAuthDB(t, &authTestDB{})
				checkConcurrentRecovery(t, store, localMFA(t, store, db), nil)
				return
			}
			db := dbtest.NewDB(t)
			store, err := auth.New(db)
			if err != nil {
				t.Fatal(err)
			}
			user := createTestUser(t, store, "alice", "oldpass1")
			codes, err := store.EnableTOTPWithBackupCodes(t.Context(), user.ID, "", 1)
			if err != nil {
				t.Fatal(err)
			}
			checkConcurrentRecovery(t, store, codes[0], db)
		})
	}
}

func checkConcurrentRecovery(t *testing.T, store *auth.Store, code string, pg *sql.DB) {
	password, body := mfaRequest(t, store, false, code)
	oauth, exchange := mfaRequest(t, store, true, code)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var tx *sql.Tx
	if pg != nil {
		tx = lockOwner(t, ctx, pg, 1)
		defer func() { _ = tx.Rollback() }()
	}
	results := make(chan int, 2)
	go func() { results <- postLoginStatus(ctx, password, body) }()
	go func() { results <- postLoginStatus(ctx, oauth, exchange) }()
	if pg != nil {
		// Both requests have passed the non-consuming check. The conditional
		// UPDATE alone must decide which one gets a session.
		waitForUserLocks(t, ctx, pg, 2)
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	first, second := <-results, <-results
	if !(first == 200 && second == 401 || first == 401 && second == 200) {
		t.Fatalf("login statuses %d and %d, want one success and one refusal", first, second)
	}
	assertSessionCount(t, store, 1, 1)
	if store.CountBackupCodes(ctx, 1) != 0 {
		t.Error("recovery code still usable")
	}
}

func TestResetWaitsForUserBeforeToken(t *testing.T) {
	for name, change := range map[string]string{
		"delete": "DELETE FROM users WHERE id = $1",
		"expire": "UPDATE auth_tokens SET expires_at = now() - interval '1 minute' WHERE user_id = $1",
	} {
		t.Run(name, func(t *testing.T) { checkBlockedReset(t, change) })
	}
}

func checkBlockedReset(t *testing.T, change string) {
	db := dbtest.NewDB(t)
	store, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	user := createTestUser(t, store, "alice", "oldpass1")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	token, err := store.CreateToken(ctx, auth.TokenResetPassword, user.ID, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	tx := lockOwner(t, ctx, db, user.ID)
	defer func() { _ = tx.Rollback() }()
	done := make(chan error, 1)
	go func() { done <- store.ResetPassword(ctx, token, "newpass1") }()
	waitForUserLocks(t, ctx, db, 1)
	// The waiting reset must have left the token free for the cascade.
	if _, err := tx.ExecContext(ctx, "SELECT 1 FROM auth_tokens WHERE user_id = $1 FOR UPDATE NOWAIT", user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, change, user.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, auth.ErrResetInvalid) {
		t.Error("reset did not reject an invalidated token")
	}
}

func waitForUserLocks(t *testing.T, ctx context.Context, db *sql.DB, want int) {
	t.Helper()
	for {
		// dbtest isolates this package in its own database. The second waiter
		// can queue behind the first instead of behind our transaction.
		var waiting int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
            WHERE datname = current_database() AND wait_event_type = 'Lock'
            AND query LIKE '%FROM users%FOR UPDATE%'`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting == want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for user row: got %d, want %d", waiting, want)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func lockOwner(t *testing.T, ctx context.Context, db *sql.DB, id int) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var locked int
	err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id = $1 FOR UPDATE", id).Scan(&locked)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	return tx
}
