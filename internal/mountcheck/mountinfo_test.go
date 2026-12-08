package mountcheck

import (
	"errors"
	"strings"
	"testing"
)

func fixture(id, root, point, mountOpts, fsType, source, superOpts string) string {
	return id + " 1 0:1 " + root + " " + point + " " + mountOpts + " shared:1 - " + fsType + " " + source + " " + superOpts + "\n"
}

func TestVerifyReadOnlyMountRequiresExactMountpointAndType(t *testing.T) {
	mountInfo := fixture("10", "/", "/", "rw,relatime", "ext4", "/dev/root", "rw") +
		fixture("11", "/", "/mnt/media", "ro,nosuid", "fuse.rclone", "drive:", "rw,user_id=1000")
	got, err := VerifyReadOnlyMount(strings.NewReader(mountInfo), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"})
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 11 || !got.ReadOnly || got.Point != "/mnt/media" {
		t.Fatalf("mount = %+v, want exact id 11 read-only mount", got)
	}
}

func TestVerifyReadOnlyMountDoesNotAcceptParentOrUnrelatedBindMount(t *testing.T) {
	parentOnly := fixture("10", "/", "/mnt", "rw", "ext4", "/dev/root", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(parentOnly), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrNotMounted) {
		t.Fatalf("parent mount accepted: err=%v, want ErrNotMounted", err)
	}
	bindLike := fixture("11", "/media", "/mnt/media", "ro,nosuid", "ext4", "/dev/data", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(bindLike), Expectation{Point: "/mnt/media", Root: "/media", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrWrongFSType) {
		t.Fatalf("unrelated bind mount accepted: err=%v, want ErrWrongFSType", err)
	}
	sameTypeDifferentSource := fixture("12", "/", "/mnt/media", "ro", "fuse.rclone", "other-remote:", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(sameTypeDifferentSource), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrWrongSource) {
		t.Fatalf("same-type unrelated mount accepted: err=%v, want ErrWrongSource", err)
	}
	bindSubtree := fixture("13", "/subdir", "/mnt/media", "ro", "fuse.rclone", "drive:", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(bindSubtree), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrWrongRoot) {
		t.Fatalf("subtree bind mount accepted: err=%v, want ErrWrongRoot", err)
	}
}

func TestVerifyReadOnlyMountDecodesLinuxEscapes(t *testing.T) {
	line := fixture("12", "/", "/mnt/Drive\\040Library", "ro", "fuse.rclone", "remote\\040name", "rw")
	got, err := VerifyReadOnlyMount(strings.NewReader(line), Expectation{Point: "/mnt/Drive Library", Root: "/", FSType: "fuse.rclone", Source: "remote name"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Point != "/mnt/Drive Library" || got.Source != "remote name" {
		t.Fatalf("decoded mount = %+v", got)
	}
}

func TestVerifyReadOnlyMountAcceptsReadOnlySuperblock(t *testing.T) {
	line := fixture("13", "/", "/mnt/ro", "rw,nosuid", "fuse.test", "remote:", "ro")
	got, err := VerifyReadOnlyMount(strings.NewReader(line), Expectation{Point: "/mnt/ro", Root: "/", FSType: "fuse.test", Source: "remote:"})
	if err != nil || !got.ReadOnly {
		t.Fatalf("read-only superblock: mount=%+v err=%v", got, err)
	}
}

func TestVerifyReadOnlyMountRejectsWritableSubmounts(t *testing.T) {
	parent := fixture("20", "/", "/srv/library", "ro", "fuse.rclone", "drive:", "rw")
	child := fixture("21", "/", "/srv/library/private", "rw", "ext4", "/dev/sdb1", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(parent+child), Expectation{Point: "/srv/library", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrSubmountPresent) {
		t.Fatalf("nested writable mount accepted: err=%v, want ErrSubmountPresent", err)
	}
	neighbor := fixture("22", "/", "/srv/library-other", "rw", "ext4", "/dev/sdb1", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(parent+neighbor), Expectation{Point: "/srv/library", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); err != nil {
		t.Fatalf("sibling mount was mistaken for submount: %v", err)
	}
}

func TestVerifyReadOnlyMountRejectsWritableAndAmbiguousStack(t *testing.T) {
	writable := fixture("14", "/", "/mnt/media", "rw", "fuse.rclone", "drive:", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(writable), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrNotReadOnly) {
		t.Fatalf("writable mount err=%v, want ErrNotReadOnly", err)
	}
	stacked := fixture("14", "/", "/mnt/media", "ro", "fuse.rclone", "drive:", "rw") +
		fixture("15", "/", "/mnt/media", "rw", "fuse.rclone", "drive:", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(stacked), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrNotReadOnly) {
		t.Fatalf("ambiguous writable overmount accepted: err=%v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("fixture read failure") }

func TestParseReadErrorFailsClosed(t *testing.T) {
	if _, err := Parse(failingReader{}); !errors.Is(err, ErrMountInfo) {
		t.Fatalf("reader error returned %v, want ErrMountInfo", err)
	}
}

func TestVerifyReadOnlyMountRejectsBadPathsAndMalformedInput(t *testing.T) {
	valid := fixture("16", "/", "/mnt/media", "ro", "fuse.rclone", "drive:", "rw")
	for _, path := range []string{"", "relative", "/mnt/../media", "/mnt//media"} {
		if _, err := VerifyReadOnlyMount(strings.NewReader(valid), Expectation{Point: path, Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrInvalidPath) {
			t.Errorf("path %q err=%v, want ErrInvalidPath", path, err)
		}
	}
	if _, err := VerifyReadOnlyMount(strings.NewReader(valid), Expectation{Point: "/mnt/media", Root: "/", Source: "drive:"}); !errors.Is(err, ErrInvalidExpectation) {
		t.Errorf("empty expected type err=%v, want ErrInvalidPath", err)
	}
	for _, malformed := range []string{"", "not mountinfo\n", fixture("17", "/", "/mnt/bad\\777", "ro", "fuse.rclone", "drive:", "rw")} {
		if _, err := Parse(strings.NewReader(malformed)); !errors.Is(err, ErrMountInfo) {
			t.Errorf("malformed input %q err=%v, want ErrMountInfo", malformed, err)
		}
	}
	contradictory := fixture("18", "/", "/mnt/media", "ro,rw", "fuse.rclone", "drive:", "rw")
	if _, err := VerifyReadOnlyMount(strings.NewReader(contradictory), Expectation{Point: "/mnt/media", Root: "/", FSType: "fuse.rclone", Source: "drive:"}); !errors.Is(err, ErrMountInfo) {
		t.Errorf("contradictory options err=%v, want ErrMountInfo", err)
	}
}
