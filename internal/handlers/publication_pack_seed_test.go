package handlers

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

type packSeedRecorder struct {
	owner int64
	key   publicationintent.PackKey
	start bool
	err   error
}

func (r *packSeedRecorder) SetPackSeed(_ context.Context, owner int64, k publicationintent.PackKey, start bool) (int64, error) {
	r.owner, r.key, r.start = owner, k, start
	return 300, r.err
}

func TestPackSeedRoutes(t *testing.T) {
	r := gin.New()
	group := r.Group("/api/publication", func(c *gin.Context) { c.Set(publicationUserKey, int64(7)) })
	seeds := &packSeedRecorder{}
	registerPackSeed(group, seeds)
	url := "/api/publication/packs/" + packTestHash + "/seed"
	if got, _ := call(t, r, http.MethodPost, url, `{`); got != http.StatusBadRequest {
		t.Fatal(got)
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		status, body := call(t, r, method, url, `{"accountId":"a","logicalId":"l","owner":9}`)
		if status != 200 || body != `{"changed":300}` || seeds.owner != 7 || seeds.start != (method == http.MethodPost) || seeds.key != (publicationintent.PackKey{InfoHash: packTestHash, AccountID: "a", LogicalID: "l"}) {
			t.Fatalf("%s %d %s %+v", method, status, body, seeds)
		}
	}
	for err, want := range map[error]int{publicationintent.ErrInvalid: 400, publicationintent.ErrNotFound: 404, publicationintent.ErrSeedNotGranted: 403, publicationintent.ErrNotSeedable: 422, publicationintent.ErrLeaseLost: 409} {
		seeds.err = err
		if got, _ := call(t, r, http.MethodPost, url, `{}`); got != want {
			t.Fatalf("%v got %d want %d", err, got, want)
		}
	}
}
