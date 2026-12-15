package handlers

import (
	"testing"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// fakeRates is a progress that also knows each upload's speed.
type fakeRates struct {
	fakeProgress
	rates map[string]int64
}

func (f fakeRates) RateBps(id string) (int64, bool) {
	r, ok := f.rates[id]
	return r, ok
}

// A running upload reports its speed with its bytes, whatever node runs it;
// a progress without speeds reports none.
func TestViewsCarryUploadRate(t *testing.T) {
	p := fakeRates{fakeProgress: fakeProgress{"a": 10, "b": 20}, rates: map[string]int64{"a": 3, "b": 4}}
	v := viewOf(publicationintent.Intent{ID: "a", State: publicationintent.Publishing}, p)
	if v.RateBps == nil || *v.RateBps != 3 || v.ProgressBytes == nil || *v.ProgressBytes != 10 {
		t.Fatalf("view = %+v", v)
	}
	if v := viewOf(publicationintent.Intent{ID: "a", State: publicationintent.Publishing}, fakeProgress{"a": 1}); v.RateBps != nil {
		t.Fatal("no speed without PublicationRates")
	}
	if v := viewOf(publicationintent.Intent{ID: "a", State: publicationintent.RemoteVerified}, p); v.RateBps != nil {
		t.Fatal("a finished upload has no speed")
	}
	pack := packViewOf(publicationintent.PackSummary{RunningIDs: []string{"a", "b", "c"}}, p)
	if pack.RateBps == nil || *pack.RateBps != 7 || *pack.ProgressBytes != 30 {
		t.Fatalf("pack = %+v", pack)
	}
	if pack := packViewOf(publicationintent.PackSummary{RunningIDs: []string{"c"}}, p); pack.RateBps != nil || pack.ProgressBytes != nil {
		t.Fatalf("nothing running here: %+v", pack)
	}
}
