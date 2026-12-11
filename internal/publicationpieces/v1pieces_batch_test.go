package publicationpieces

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

// bindViaBinder is BindV1File through a V1Binder.
func bindViaBinder(mi []byte, hash metainfo.Hash, index int, size int64) (*V1File, error) {
	b, err := NewV1Binder(mi, hash)
	if err != nil {
		return nil, err
	}
	return b.Bind(index, size)
}

// sameVerdict holds the binder to BindV1File: both accept with an identical
// binding, or both refuse with ErrAdmission.
func sameVerdict(t *testing.T, name string, mi []byte, hash metainfo.Hash, index int, size int64) {
	t.Helper()
	want, wantErr := BindV1File(mi, hash, index, size)
	got, gotErr := bindViaBinder(mi, hash, index, size)
	if (wantErr == nil) != (gotErr == nil) {
		t.Fatalf("%s: BindV1File err=%v, binder err=%v", name, wantErr, gotErr)
	}
	if wantErr != nil {
		if !errors.Is(gotErr, ErrAdmission) || got != nil {
			t.Fatalf("%s: binder refusal %v (%+v), want ErrAdmission like %v", name, gotErr, got, wantErr)
		}
		return
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("%s: binder bound %+v, BindV1File %+v", name, got, want)
	}
}

// Property: over random packs (sizes, piece lengths, zero-length files) and
// every file index plus out-of-range ones, the binder agrees with BindV1File
// on acceptance and on the exact binding.
func TestV1BinderAgreesWithBindV1File(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 5))
	for round := 0; round < 40; round++ {
		n := 1 + r.IntN(12)
		sizes := make([]int64, n)
		for i := range sizes {
			if r.IntN(6) == 0 {
				sizes[i] = 0
			} else {
				sizes[i] = 1 + r.Int64N(90)
			}
		}
		sizes[r.IntN(n)] = 1 + r.Int64N(40) // never an empty torrent
		f := buildV1WithSeed(t, uint64(round), 9, int64(1+r.IntN(32)), sizes...)
		for i := -1; i <= n; i++ {
			size := int64(0)
			if i >= 0 && i < n {
				size = sizes[i]
			}
			sameVerdict(t, "exact", f.metainfo, f.infoHash, i, size)
			sameVerdict(t, "size+1", f.metainfo, f.infoHash, i, size+1)
			sameVerdict(t, "size unknown", f.metainfo, f.infoHash, i, -1)
		}
	}
}

func TestV1BinderRefusesTheDocumentLikeBindV1File(t *testing.T) {
	f, target := standard(t)
	other := buildV1(t, 8, 5, 21, 6)
	empty := encodeMetainfo(t, map[string]any{"name": "x", "piece length": 8, "pieces": "", "length": 0})
	for name, c := range map[string]struct {
		mi   []byte
		hash metainfo.Hash
	}{
		"no metainfo":          {nil, f.infoHash},
		"no identity":          {f.metainfo, metainfo.Hash{}},
		"another identity":     {f.metainfo, other.infoHash},
		"swapped document":     {other.metainfo, f.infoHash},
		"truncated document":   {f.metainfo[:len(f.metainfo)/2], f.infoHash},
		"empty torrent":        {empty, metainfo.HashBytes(empty)},
		"one hash too many":    {encodeMetainfo(t, map[string]any{"name": "x", "piece length": 8, "pieces": string(f.info.Pieces) + string(f.info.Pieces[:20]), "length": 31}), metainfo.Hash{}},
		"hashes not multiple":  {encodeMetainfo(t, map[string]any{"name": "x", "piece length": 8, "pieces": string(f.info.Pieces) + "abc", "length": 31}), metainfo.Hash{}},
		"meta version 2 (v2)":  {encodeMetainfo(t, map[string]any{"meta version": 2, "name": "x", "piece length": 8, "pieces": string(f.info.Pieces), "length": 31}), metainfo.Hash{}},
		"zero piece length":    {encodeMetainfo(t, map[string]any{"name": "x", "piece length": 0, "pieces": string(f.info.Pieces), "length": 31}), metainfo.Hash{}},
		"negative file length": {encodeMetainfo(t, map[string]any{"name": "x", "piece length": 8, "pieces": string(f.info.Pieces[:20]), "files": []any{map[string]any{"length": -5, "path": []any{"a"}}}}), metainfo.Hash{}},
	} {
		hash := c.hash
		if hash == (metainfo.Hash{}) && name != "no identity" && len(c.mi) > 0 {
			if mi, err := metainfo.Load(bytes.NewReader(c.mi)); err == nil {
				hash = mi.HashInfoBytes()
			}
		}
		sameVerdict(t, name, c.mi, hash, target, 20)
		if _, err := NewV1Binder(c.mi, hash); err == nil && name != "one hash too many" && name != "hashes not multiple" {
			// Every document-level refusal must already refuse the binder;
			// a piece-count mismatch is refused per file (as BindV1File does).
			t.Fatalf("%s: binder admitted a document BindV1File refuses", name)
		}
	}
}

func TestV1BinderReportsTheFileList(t *testing.T) {
	f := buildV1(t, 8, 5, 0, 21)
	b, err := NewV1Binder(f.metainfo, f.infoHash)
	if err != nil {
		t.Fatal(err)
	}
	if b.NumFiles() != 3 {
		t.Fatalf("NumFiles=%d, want 3", b.NumFiles())
	}
	for i, want := range []int64{5, 0, 21} {
		if l, ok := b.FileLength(i); !ok || l != want {
			t.Fatalf("FileLength(%d)=%d,%v want %d", i, l, ok, want)
		}
	}
	for _, i := range []int{-1, 3} {
		if _, ok := b.FileLength(i); ok {
			t.Fatalf("FileLength(%d) reported a file", i)
		}
	}
}
