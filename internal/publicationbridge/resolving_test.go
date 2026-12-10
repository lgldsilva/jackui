package publicationbridge

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/anacrolix/torrent/metainfo"
)

type mapMetainfo map[metainfo.Hash][]byte

func (m mapMetainfo) Metainfo(_ context.Context, h metainfo.Hash) ([]byte, error) {
	if doc, ok := m[h]; ok {
		return doc, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrNoMetainfo, h.HexString())
}

type stubResolver struct {
	cache    mapMetainfo
	answer   metainfo.Hash
	err      error
	magnets  []string
	deadline bool
}

func (r *stubResolver) ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error) {
	r.magnets = append(r.magnets, magnet)
	_, r.deadline = ctx.Deadline()
	if r.err != nil {
		return metainfo.Hash{}, r.err
	}
	r.cache[r.answer] = []byte("doc")
	return r.answer, nil
}

type failingStore struct{ err error }

func (f failingStore) Metainfo(context.Context, metainfo.Hash) ([]byte, error) { return nil, f.err }

func TestResolvingMetainfo(t *testing.T) {
	ctx := context.Background()
	var h, other metainfo.Hash
	h[0], other[0] = 1, 2
	t.Run("cached: no fetch", func(t *testing.T) {
		cache := mapMetainfo{h: []byte("cached")}
		res := &stubResolver{cache: cache, answer: h}
		doc, err := ResolvingMetainfo{Store: cache, Resolver: res}.Metainfo(ctx, h)
		if err != nil || string(doc) != "cached" || len(res.magnets) != 0 {
			t.Fatalf("doc=%q err=%v fetches=%d", doc, err, len(res.magnets))
		}
	})
	t.Run("missing: fetched by bare infohash", func(t *testing.T) {
		cache := mapMetainfo{}
		res := &stubResolver{cache: cache, answer: h}
		doc, err := ResolvingMetainfo{Store: cache, Resolver: res, Timeout: time.Second}.Metainfo(ctx, h)
		if err != nil || string(doc) != "doc" {
			t.Fatalf("doc=%q err=%v", doc, err)
		}
		if len(res.magnets) != 1 || res.magnets[0] != "magnet:?xt=urn:btih:"+h.HexString() || !res.deadline {
			t.Fatalf("fetches=%v deadline=%v, want one bounded bare-infohash fetch", res.magnets, res.deadline)
		}
	})
	for name, res := range map[string]*stubResolver{
		"fetch fails":         {cache: mapMetainfo{}, err: errors.New("no peers")},
		"another torrent got": {cache: mapMetainfo{}, answer: other},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ResolvingMetainfo{Store: res.cache, Resolver: res}.Metainfo(ctx, h)
			if !errors.Is(err, ErrNoMetainfo) {
				t.Fatalf("err=%v, want ErrNoMetainfo (the intent is retried)", err)
			}
		})
	}
	t.Run("shared by the creating node: no fetch", func(t *testing.T) {
		res := &stubResolver{cache: mapMetainfo{}, answer: h}
		doc, err := ResolvingMetainfo{Store: mapMetainfo{}, Shared: mapMetainfo{h: []byte("shared")}, Resolver: res}.Metainfo(ctx, h)
		if err != nil || string(doc) != "shared" || len(res.magnets) != 0 {
			t.Fatalf("doc=%q err=%v fetches=%d", doc, err, len(res.magnets))
		}
	})
	t.Run("not shared either: fetched", func(t *testing.T) {
		cache := mapMetainfo{}
		res := &stubResolver{cache: cache, answer: h}
		doc, err := ResolvingMetainfo{Store: cache, Shared: mapMetainfo{}, Resolver: res}.Metainfo(ctx, h)
		if err != nil || string(doc) != "doc" || len(res.magnets) != 1 {
			t.Fatalf("doc=%q err=%v fetches=%d", doc, err, len(res.magnets))
		}
	})
	t.Run("no resolver", func(t *testing.T) {
		if _, err := (ResolvingMetainfo{Store: mapMetainfo{}}).Metainfo(ctx, h); !errors.Is(err, ErrNoMetainfo) {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("other store errors are not fetched over", func(t *testing.T) {
		res := &stubResolver{cache: mapMetainfo{}, answer: h}
		if _, err := (ResolvingMetainfo{Store: failingStore{err: ErrInvalid}, Resolver: res}).Metainfo(ctx, h); !errors.Is(err, ErrInvalid) || len(res.magnets) != 0 {
			t.Fatalf("err=%v fetches=%d", err, len(res.magnets))
		}
	})
}
