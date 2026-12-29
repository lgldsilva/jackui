package handlers

import (
	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/library"
	"github.com/lgldsilva/jackui/internal/local"
	"net/http/httptest"
	"testing"
)

func TestLibraryFolderPermissionIsIndependentOfCurtain(t *testing.T) {
	db := dbtest.NewDB(t)
	store, err := auth.New(db)
	if err != nil {
		t.Fatal(err)
	}
	uid, err := store.CreateUser(t.Context(), "ana", "pw-123456789", auth.RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(t.Context(), `INSERT INTO resource_permissions(user_id,mount,mount_key,path,actions,deny) VALUES ($1,'Films',repeat('0',64),'blocked',ARRAY['play'],true)`, uid); err != nil {
		t.Fatal(err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/api/library", nil)
	c.Request.Header.Set("X-JackUI-Reveal-Hidden", "1")
	auth.SetClaims(c, &auth.Claims{UserID: uid, Username: "ana"})
	c.Set("access.service", access.New(db, local.NewBrowser([]config.ExternalMount{{Name: "Films", Path: t.TempDir()}})))
	entries := []library.Entry{{InfoHash: "torrent"}, {InfoHash: localLibHash("Films", "allowed/a.mp4")}, {InfoHash: localLibHash("Films", "blocked/b.mp4")}, {InfoHash: localLibHash("Missing", "other")}, {InfoHash: "local-malformed"}}
	result, err := dropHiddenLocalLibrary(c, nil, entries, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != 2 || result[0].InfoHash != "torrent" || result[1].InfoHash != localLibHash("Films", "allowed/a.mp4") {
		t.Fatalf("%+v", result)
	}
}
