package preview

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"testing"
)

// Match the previous sort.Slice traversal, including its ordering of equal
// natural keys. Interleaving smaller and larger entries forces real swaps.
func TestComicPagesLargeTieGroup(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	var want []string
	for i := 1; i <= 32; i++ {
		for _, name := range []string{
			fmt.Sprintf("Page%d.JPG", i+2),
			fmt.Sprintf("page%0*d.jpg", i, 2),
			fmt.Sprintf("PAGE%0*d.jpg", i, 0),
		} {
			if _, err := w.Create(name); err != nil {
				t.Fatal(err)
			}
			want = append(want, name)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	sort.Slice(want, func(i, j int) bool { return NaturalLess(want[i], want[j]) })
	got, err := ComicPages(sourceFromBytes(buf.Bytes()), FormatZip)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("comic page order changed: got %q, want %q", got, want)
	}
}

func TestComicPagesRejectsCorruptArchive(t *testing.T) {
	src := sourceFromBytes([]byte("invalid archive"))
	if pages, err := ComicPages(src, FormatZip); !errors.Is(err, zip.ErrFormat) || pages != nil {
		t.Fatalf("expected no pages and a ZIP format error, got %v, %v", pages, err)
	}
}

func TestComicPagesPropagatesSourceError(t *testing.T) {
	src := Source{OpenSeq: func() (io.ReadCloser, error) { return nil, io.ErrClosedPipe }}
	for _, format := range []Format{FormatTar, FormatTarGz, FormatRar} {
		if pages, err := ComicPages(src, format); !errors.Is(err, io.ErrClosedPipe) || pages != nil {
			t.Errorf("%v: expected no pages and source error, got %v, %v", format, pages, err)
		}
	}
}
