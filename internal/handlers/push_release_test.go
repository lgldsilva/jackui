package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/push"
)

const releaseEndpoint = "https://203.0.113.7/browser"

func subBody(p256dh, auth string) map[string]any {
	return map[string]any{"endpoint": releaseEndpoint, "keys": map[string]string{"p256dh": p256dh, "auth": auth}}
}

func releaseRouter(store *push.Store) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/auth/push/release", PushRelease(store)) // no session on purpose
	for name, id := range map[string]int{"one": 1, "two": 2} {
		authn := func(c *gin.Context) { setAuth(c, id, false) }
		r.POST("/"+name+"/subscribe", authn, PushSubscribe(store))
		r.POST("/"+name+"/unsubscribe", authn, PushUnsubscribe(store))
		r.GET("/"+name+"/mine", authn, PushMine(store))
	}
	return r
}

func isMine(t *testing.T, r *gin.Engine, who string) bool {
	t.Helper()
	sum := sha256.Sum256([]byte(releaseEndpoint))
	w := pushDo(r, "GET", "/"+who+"/mine?id="+hex.EncodeToString(sum[:]), nil)
	var out struct {
		Mine *bool `json:"mine"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK || out.Mine == nil {
		t.Fatalf("mine(%s): %d %s", who, w.Code, w.Body.String())
	}
	return *out.Mine
}

func TestPushRelease_WorksWithoutSessionOnProofOfPossession(t *testing.T) {
	store, _ := pushStores(t)
	r := releaseRouter(store)
	if w := pushDo(r, "POST", "/one/subscribe", subBody("p", "a")); w.Code != http.StatusOK {
		t.Fatalf("subscribe: %d %s", w.Code, w.Body.String())
	}
	if !isMine(t, r, "one") || isMine(t, r, "two") {
		t.Fatal("the subscription must be user 1's only")
	}
	// Wrong keys: same answer as a real release, but nothing is removed.
	if w := pushDo(r, "POST", "/api/auth/push/release", subBody("p", "guess")); w.Code != http.StatusNoContent {
		t.Fatalf("mismatched release: %d", w.Code)
	}
	if !isMine(t, r, "one") {
		t.Fatal("released without the browser's keys")
	}
	if w := pushDo(r, "POST", "/api/auth/push/release", subBody("p", "a")); w.Code != http.StatusNoContent {
		t.Fatalf("release: %d %s", w.Code, w.Body.String())
	}
	if isMine(t, r, "one") {
		t.Fatal("still bound after signing out")
	}
}

func TestPushRelease_RejectsIncompleteSubscription(t *testing.T) {
	store, _ := pushStores(t)
	r := releaseRouter(store)
	for _, body := range []any{nil, map[string]any{}, map[string]any{"endpoint": releaseEndpoint}, subBody("p", ""), subBody("", "a")} {
		if w := pushDo(r, "POST", "/api/auth/push/release", body); w.Code != http.StatusBadRequest {
			t.Fatalf("release %v: %d, want 400", body, w.Code)
		}
	}
}

func TestPush_AnotherUserCannotTakeOrRemoveTheBinding(t *testing.T) {
	store, _ := pushStores(t)
	r := releaseRouter(store)
	pushDo(r, "POST", "/one/subscribe", subBody("p", "a"))
	if w := pushDo(r, "POST", "/two/subscribe", subBody("evil", "evil")); w.Code != http.StatusConflict {
		t.Fatalf("takeover: %d %s, want 409", w.Code, w.Body.String())
	}
	pushDo(r, "POST", "/two/unsubscribe", map[string]any{"endpoint": releaseEndpoint})
	if !isMine(t, r, "one") || isMine(t, r, "two") {
		t.Fatal("user 2 changed user 1's binding without having the browser")
	}
}

func TestPushReleaseAndMine_StoreFailures(t *testing.T) {
	off := releaseRouter(nil)
	pool := dbtest.NewDB(t)
	closed, err := push.New(pool)
	if err != nil {
		t.Fatal(err)
	}
	_ = pool.Close()
	broken := releaseRouter(closed)
	for _, c := range []struct {
		r    *gin.Engine
		want int
	}{{off, http.StatusServiceUnavailable}, {broken, http.StatusInternalServerError}} {
		w := pushDo(c.r, "POST", "/api/auth/push/release", subBody("p", "a"))
		if w.Code != c.want || strings.Contains(w.Body.String(), "sql") {
			t.Fatalf("release: %d %s, want %d", w.Code, w.Body.String(), c.want)
		}
		if w := pushDo(c.r, "GET", "/one/mine?id=x", nil); w.Code != c.want {
			t.Fatalf("mine: %d, want %d", w.Code, c.want)
		}
	}
}
