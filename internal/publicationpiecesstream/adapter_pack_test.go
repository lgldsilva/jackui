package publicationpiecesstream

import (
	"errors"
	"reflect"
	"testing"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// AdmitPack + File reaches Admit's verdict for every file and size: the same
// binding when Admit accepts, a refusal under the same policy otherwise.
func TestAdmitPackAgreesWithAdmit(t *testing.T) {
	fx := buildFixture(t, 3)
	pack, err := AdmitPack(fx.Metainfo, fx.InfoHash)
	if err != nil {
		t.Fatal(err)
	}
	if pack.NumFiles() != len(specs) {
		t.Fatalf("NumFiles=%d", pack.NumFiles())
	}
	for i := -1; i <= len(specs); i++ {
		for _, delta := range []int64{0, 1, -1} {
			size := int64(1) + delta
			if i >= 0 && i < len(specs) {
				size = specs[i].Length + delta
				if l, ok := pack.FileLength(i); !ok || l != specs[i].Length {
					t.Fatalf("FileLength(%d)=%d,%v", i, l, ok)
				}
			}
			want, wantErr := Admit(fx.Metainfo, fx.InfoHash, i, size)
			got, gotErr := pack.File(i, size)
			if (wantErr == nil) != (gotErr == nil) {
				t.Fatalf("file %d size %d: Admit err=%v, pack err=%v", i, size, wantErr, gotErr)
			}
			if wantErr != nil {
				if errors.Is(wantErr, ErrPiecesPolicy) != errors.Is(gotErr, ErrPiecesPolicy) {
					t.Fatalf("file %d: Admit refused %v, pack %v", i, wantErr, gotErr)
				}
				continue
			}
			if !reflect.DeepEqual(want.File(), got) {
				t.Fatalf("file %d: pack bound %+v, Admit %+v", i, got, want.File())
			}
		}
	}
}

// The whole-document refusals of Admit refuse the pack up front.
func TestAdmitPackRefusesWhatAdmitRefuses(t *testing.T) {
	fx := buildFixture(t, 4)
	attr := withAttr(t, fx)
	if _, _, err := publicationstream.AdmitMetainfo(attr); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	for name, c := range map[string]struct {
		doc  []byte
		hash metainfo.Hash
		want error
	}{
		"empty":            {nil, fx.InfoHash, ErrInvalid},
		"integer announce": {append([]byte("d8:announcei0e"), fx.Metainfo[1:]...), fx.InfoHash, ErrStreamPolicy},
		"magnet only":      {[]byte("d8:announce39:http://tracker.example.invalid/announcee"), fx.InfoHash, ErrStreamPolicy},
		"another identity": {fx.Metainfo, metainfo.Hash{1}, ErrPiecesPolicy},
		"attr extension":   {attr, metainfo.HashBytes(infoBytes(t, attr)), ErrPiecesPolicy},
	} {
		if _, err := AdmitPack(c.doc, c.hash); !errors.Is(err, c.want) {
			t.Fatalf("%s: err=%v want %v", name, err, c.want)
		}
		if c.doc != nil {
			if _, err := Admit(c.doc, c.hash, 0, specs[0].Length); !errors.Is(err, c.want) {
				t.Fatalf("%s: Admit err=%v want %v (fixture drift)", name, err, c.want)
			}
		}
	}
}
