package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/downloads"
)

type fakeLocalSeed struct {
	hash          metainfo.Hash
	pinned, local bool
}

func (f *fakeLocalSeed) StartLocalSeed(h metainfo.Hash, index int, save func() bool) bool {
	f.pinned = h == f.hash && index == 0 && f.local && save()
	return f.pinned
}

func TestStartLocalSeed(t *testing.T) {
	db := dbtest.NewIsolatedDB(t)
	dbtest.SeedUsers(t, db, 1, 2)
	store, err := downloads.New(db)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLocalSeed{}
	h := strings.Repeat("ab", 20)
	if err := f.hash.FromHexString(h); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := db.QueryRow(`INSERT INTO downloads(user_id,info_hash,file_index,file_path,file_size,name,magnet,status)
 VALUES(1,$1,0,'file',100,'file','magnet','completed') RETURNING id`, h).Scan(&id); err != nil {
		t.Fatal(err)
	}
	call := func(uid, want int) {
		t.Helper()
		r := gin.New()
		r.POST("/:id", func(c *gin.Context) { auth.SetClaims(c, &auth.Claims{UserID: uid, Role: auth.RoleUser}) }, DownloadsStartSeed(store, f))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/"+strconv.Itoa(id), nil))
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	call(2, 404)
	call(1, 409)
	if f.pinned {
		t.Fatal("missing copy pinned")
	}
	f.local = true
	call(1, 204)
	got, err := store.Get(context.Background(), 1, id)
	if err != nil || !got.SeedAfter || !f.pinned {
		t.Fatal(err)
	}
	if _, err := db.Exec("UPDATE downloads SET archived_at=now() WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	call(1, 409)
}
