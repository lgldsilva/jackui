package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/driveplayback"
	"github.com/lgldsilva/jackui/internal/middleware"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/seedgoal"
	"github.com/lgldsilva/jackui/internal/streamer"
)

func TestGoalHiddenDetached(t *testing.T) {
	f := newDLHiddenFixture(t)
	db := dbtest.NewDB(t)
	if _, err := db.Exec("INSERT INTO seed_goals(user_id,info_hash,selected,removed_at) VALUES($1,repeat('a',40),'{0}',now()),($2,repeat('b',40),'{0}',now())", f.alice, f.bob); err != nil {
		t.Fatal(err)
	}
	if err := f.fav.SetLocalPathHidden(t.Context(), f.alice, "Movies", "private", true); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("auth.claims", &auth.Claims{UserID: f.alice, Role: auth.RoleUser}) }, middleware.RevealHidden())
	r.GET("/", SeedGoals(&seedgoal.Watch{DB: db}, f.s, f.browser, f.authSt))
	for _, reveal := range []bool{false, true} {
		req := httptest.NewRequest("GET", "/", nil)
		if reveal {
			req.Header.Set("X-JackUI-Reveal-Hidden", "1")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 200 || !reveal && w.Body.String() != "[]" || reveal && (!strings.Contains(w.Body.String(), strings.Repeat("a", 40)) || strings.Contains(w.Body.String(), strings.Repeat("b", 40))) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
}

func TestGoalPrivateDriveProof(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 1, 2)
	const hash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	privateroots.Default.Replace([]string{"/private"})
	t.Cleanup(func() { privateroots.Default.Replace(nil) })
	for _, q := range []string{
		`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status,keep_seeding)
 VALUES(2,$1,0,'/private/u2/test',100,'test','','completed',true)`,
		`INSERT INTO publication_tracker_domains VALUES(1,$1,'amigos-share.club')`,
		`INSERT INTO publication_intents(id,idempotency_key,owner_id,source_node_id,source_path,asset_id,asset_version,destination_id,
 target_account_id,content_size,content_digest_algorithm,content_digest,state,revision,display_name,remote_dir,remote_account_id,
 remote_object_id,remote_version,verification_method,verification_algorithm,verification_digest,verified_at)
 VALUES('a','a',1,'node-a','swarm/'||$1||'/0','a',$1,'private','acct',100,'sha256',repeat('a',64),'remote_verified',1,'file','u1',
 'acct','obj','rev','exact_version_full_read','sha256',repeat('a',64),now()-interval '4 hours')`,
	} {
		if _, err := db.Exec(q, hash); err != nil {
			t.Fatal(err)
		}
	}
	store, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
	guard, err := driveplayback.New(driveplayback.Config{DB: db, Downloads: store, Streamer: streamer.NewForTesting()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if !guard.HiddenActive(ctx, 1, []string{hash})[hash] || guard.HiddenActive(ctx, 2, []string{hash})[hash] {
		t.Fatal("private fixture visible to wrong owner")
	}
	w := seedgoal.Watch{DB: db, HiddenActive: guard.CheckHiddenActive, Observe: func(map[string]bool) map[string]seedgoal.Proof {
		t.Fatal("inspected another owner's private handle")
		return nil
	}}
	v, err := w.List(ctx, 1, nil)
	if err != nil || len(v) != 1 || v[0].Reason != "seed_not_requested" {
		t.Fatal(err, v)
	}
	ns, err := w.Tick(ctx, time.Now())
	if err != nil || len(ns) != 1 || ns[0].Owner != 1 || !strings.Contains(ns[0].Body, "seed_not_requested") {
		t.Fatal(err, ns)
	}
}
