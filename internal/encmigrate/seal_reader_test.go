package encmigrate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/atrestfs"
)

func TestSealReaderStreamsVerifiedContainer(t *testing.T) {
	ns, key := readerFixture(t)
	data := bytes.Repeat([]byte("stream"), 10000)
	var seen int64
	sum, err := SealReader(context.Background(), ns, key, bytes.NewReader(data), int64(len(data)), "Up/clip.mkv", func(n int64) { seen += n })
	if err != nil {
		t.Fatal(err)
	}
	if want := sha256.Sum256(data); !bytes.Equal(sum, want[:]) {
		t.Fatal("digest differs")
	}
	if seen != int64(len(data)) {
		t.Fatalf("progress = %d", seen)
	}
	got := readDecrypted(t, ns, key, "Up/clip.mkv")
	if !bytes.Equal(got, data) {
		t.Fatal("container content differs")
	}
	if _, err := SealReader(context.Background(), ns, key, strings.NewReader("x"), 1, "Up/clip.mkv", nil); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("overwrite = %v", err)
	}
}

func TestSealReaderRejectsWrongSizesAndInput(t *testing.T) {
	ns, key := readerFixture(t)
	ctx := context.Background()
	if _, err := SealReader(ctx, ns, key, strings.NewReader("ab"), 3, "short.bin", nil); err == nil {
		t.Fatal("short source accepted")
	}
	if _, err := SealReader(ctx, ns, key, strings.NewReader("abcd"), 3, "long.bin", nil); err == nil {
		t.Fatal("long source accepted")
	}
	for _, rel := range []string{"short.bin", "long.bin"} {
		if _, err := ns.Resolve(rel); err == nil {
			t.Fatalf("%s published", rel)
		}
	}
	if _, err := SealReader(ctx, nil, key, strings.NewReader(""), 0, "x", nil); err == nil {
		t.Fatal("nil namespace accepted")
	}
	if _, err := SealReader(ctx, ns, key, strings.NewReader(""), -1, "x", nil); err == nil {
		t.Fatal("negative size accepted")
	}
	if _, err := SealReader(ctx, ns, key, strings.NewReader(""), 0, "", nil); err == nil {
		t.Fatal("mount root accepted")
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := SealReader(cctx, ns, key, strings.NewReader("abc"), 3, "c.bin", nil); err == nil {
		t.Fatal("canceled seal accepted")
	}
	empty, err := SealReader(ctx, ns, key, strings.NewReader(""), 0, "empty.bin", nil)
	if err != nil || len(empty) != sha256.Size {
		t.Fatalf("empty = %v", err)
	}
}

func readerFixture(t *testing.T) (*atrestfs.Namespace, []byte) {
	t.Helper()
	key := testKey()
	return mustNS(t, t.TempDir(), key), key
}
