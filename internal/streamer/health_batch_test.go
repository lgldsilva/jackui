package streamer

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

func TestGetHealths(t *testing.T) {
	db := dbtest.NewDB(t)
	mc, err := NewMetadataCache(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := mc.SetHealth(t.Context(), "aa", 7, 0); err != nil {
		t.Fatal(err)
	}
	got, err := mc.GetHealths(t.Context(), []string{"aa", "bb"})
	if err != nil || len(got) != 1 || got["aa"].Seeders != 7 || !got["aa"].Available || got["aa"].CheckedAt.IsZero() {
		t.Errorf("healths = %+v (%v), want only the probed one", got, err)
	}
	var none *MetadataCache
	if got, err := none.GetHealths(t.Context(), []string{"aa"}); err != nil || len(got) != 0 {
		t.Errorf("no cache: %v %v", got, err)
	}
	_ = db.Close()
	if _, err := mc.GetHealths(t.Context(), []string{"aa"}); err == nil {
		t.Error("closed pool: want an error")
	}
}
