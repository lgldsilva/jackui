package encmigrate

import (
	"context"
	"os"
	"testing"
)

func TestSealFileReportsEveryByteOnce(t *testing.T) {
	data := make([]byte, chunkSize+123)
	for i := range data {
		data[i] = byte(i)
	}
	root, src := sealFixture(t, data)
	key := testKey()
	ns := mustNS(t, root, key)
	var total int64
	n, err := SealFile(context.Background(), ns, key, src, "Show/big.bin", func(d int64) {
		if d <= 0 {
			t.Errorf("non-positive delta %d", d)
		}
		total += d
	})
	if err != nil || n != int64(len(data)) {
		t.Fatalf("SealFile = %d, %v", n, err)
	}
	if total != int64(len(data)) {
		t.Fatalf("reported %d bytes, want %d", total, len(data))
	}
	if _, err := os.Stat(src); err == nil {
		t.Fatal("cache source kept after a successful seal")
	}
}

func TestSealFileResealsWhenExistingEntryDoesNotMatch(t *testing.T) {
	key := testKey()
	cases := map[string]func(t *testing.T, disk string){
		"plaintext at the protected name": func(t *testing.T, disk string) {
			if err := os.WriteFile(disk, []byte("not a container"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"damaged container": func(t *testing.T, disk string) {
			if err := os.WriteFile(disk, []byte("JKNC-damaged"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"same size, other content": func(t *testing.T, disk string) {
			buildContainer(t, disk, []byte("ZZZZ"), key)
		},
		"other size": func(t *testing.T, disk string) {
			buildContainer(t, disk, []byte("ZZ"), key)
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			root, src := sealFixture(t, []byte("good"))
			ns := mustNS(t, root, key)
			disk, err := ns.EnsureFile("m.bin")
			if err != nil {
				t.Fatal(err)
			}
			plant(t, disk)
			if _, err := SealFile(context.Background(), ns, key, src, "m.bin", nil); err != nil {
				t.Fatalf("SealFile: %v", err)
			}
			if got := readDecrypted(t, ns, key, "m.bin"); string(got) != "good" {
				t.Fatalf("content = %q", got)
			}
		})
	}
}
