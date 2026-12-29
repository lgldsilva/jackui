package handlers

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// Importing a torrent called like a favorite of another one keeps both, and
// files only the new one.
func TestStreamImport_SameNameKeepsTheOther(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := hgAFavStreamer(t)
	folder, err := s.Favorites().CreateFolder(t.Context(), 0, "Filmes", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.POST("/import", StreamImport(s))
	add := func(hash, extra, want string) {
		t.Helper()
		w := hgADo(r, "POST", "/import", []byte(`{"name":"Film","magnet":"magnet:?xt=urn:btih:`+strings.Repeat(hash, 40)+`"`+extra+`}`))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"`+want+`"`) {
			t.Fatalf("%d %s, want %q", w.Code, w.Body.String(), want)
		}
	}
	r.DELETE("/favorite/:name", StreamUnfavorite(s))
	add("a", "", "Film")
	add("b", `,"folderId":`+strconv.Itoa(folder.ID), "Film [bbbbbbbb]")
	list, err := s.Favorites().List(t.Context(), 0, false, true)
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v, %v, want both", list, err)
	}
	for _, f := range list {
		if filed := f.FolderID != nil; filed != (f.InfoHash == strings.Repeat("b", 40)) {
			t.Errorf("%s filed = %v", f.Name, filed)
		}
	}
	// The search card knows the title and the hash, not the stored name.
	if w := hgADo(r, "DELETE", "/favorite/Film?infoHash="+strings.Repeat("b", 40), nil); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	if list, err = s.Favorites().List(t.Context(), 0, false, true); err != nil || len(list) != 1 || list[0].Name != "Film" {
		t.Errorf("left %+v, %v", list, err)
	}
}
