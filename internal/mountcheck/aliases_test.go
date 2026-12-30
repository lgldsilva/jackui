package mountcheck

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

const bindTable = `1 0 0:50 / / rw - overlay overlay rw
2 1 8:1 /srv/cache /data/streams rw - ext4 /dev/sda1 rw
3 1 8:1 /srv/cache/Pack/sub /media/show rw - ext4 /dev/sda1 rw
4 1 8:1 /srv/library /media/library rw - ext4 /dev/sda1 rw
5 1 8:2 /srv/cache /other rw - ext4 /dev/sdb1 rw
`

func TestAliases(t *testing.T) {
	mounts, err := Parse(strings.NewReader(bindTable))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		mount int
		path  string
		want  []string
	}{
		"a folder inside another mount": {3, "/media/show/e1.mkv", []string{"/media/show/e1.mkv", "/data/streams/Pack/sub/e1.mkv"}},
		"the other way round":           {2, "/data/streams/Pack/sub/e1.mkv", []string{"/data/streams/Pack/sub/e1.mkv", "/media/show/e1.mkv"}},
		"the root of the mount":         {3, "/media/show", []string{"/media/show", "/data/streams/Pack/sub"}},
		"outside the bound folder":      {2, "/data/streams/Pack/e1.mkv", []string{"/data/streams/Pack/e1.mkv"}},
		"a similar name":                {2, "/data/streams/Pack/sub2/e1.mkv", []string{"/data/streams/Pack/sub2/e1.mkv"}},
		"another disk":                  {5, "/other/Pack/sub/e1.mkv", []string{"/other/Pack/sub/e1.mkv"}},
		"no bind":                       {1, "/etc/x", []string{"/etc/x"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := Aliases(mounts, tc.mount, tc.path); err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
	for name, tc := range map[string]struct {
		mount int
		path  string
	}{"a mount not in the table": {9, "/etc/x"}, "a path not on that mount": {3, "/data/streams/x"}} {
		if _, err := Aliases(mounts, tc.mount, tc.path); !errors.Is(err, ErrUnknownMount) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMountID(t *testing.T) {
	if _, err := MountID(nil); !errors.Is(err, ErrDescriptorInfo) {
		t.Errorf("no file: %v", err)
	}
	f, err := os.Open(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if id, err := MountID(f); err != nil || VerifyOpenFileMount(f, Mount{ID: id}) != nil {
		t.Errorf("id %d, %v", id, err)
	}
	_ = f.Close()
	if _, err := MountID(f); !errors.Is(err, ErrDescriptorInfo) {
		t.Errorf("closed: %v", err)
	}
}
