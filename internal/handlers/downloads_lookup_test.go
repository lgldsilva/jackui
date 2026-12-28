package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/downloads"
)

func TestDownloadsLookup(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := newDownloadsStore(t)
	hash := strings.Repeat("ab", 20)
	if _, err := store.Create(t.Context(), downloads.Download{InfoHash: hash, FileIndex: 3, Magnet: "m", Name: "n"}); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.POST("/lookup", DownloadsLookup(store, nil, nil, nil))
	for _, tc := range []struct {
		name, hashes string
		code         int
		want         string
	}{
		{"found", `"` + strings.ToUpper(hash) + `"`, http.StatusOK, `[{"infoHash":"` + hash + `","fileIndex":3}]`},
		{"unknown", `"` + strings.Repeat("0", 40) + `"`, http.StatusOK, `[]`},
		{"none", ``, http.StatusBadRequest, ""},
		{"malformed", `"abc"`, http.StatusBadRequest, ""},
		{"too many", strings.TrimSuffix(strings.Repeat(`"`+hash+`",`, 1001), ","), http.StatusBadRequest, ""},
		{"too big", `"` + strings.Repeat("a", lookupBodyCap) + `"`, http.StatusBadRequest, ""},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/lookup", strings.NewReader(`{"infoHashes":[`+tc.hashes+`]}`)))
		if w.Code != tc.code || (tc.want != "" && w.Body.String() != tc.want) {
			t.Errorf("%s: %d %.200s", tc.name, w.Code, w.Body)
		}
	}
}
