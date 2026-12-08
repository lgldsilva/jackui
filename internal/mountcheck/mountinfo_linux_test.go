//go:build linux

package mountcheck

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestParseCurrentLinuxMountInfo(t *testing.T) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		t.Fatal(err)
	}
	mounts, parseErr := Parse(f)
	closeErr := f.Close()
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	for _, m := range mounts {
		if m.Point == "/" {
			return
		}
	}
	t.Fatal("current Linux mount table has no root mount")
}

func TestVerifyOpenFileMountMatchesKernelDescriptor(t *testing.T) {
	f, err := os.Open("/")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Errorf("close fixture descriptor: %v", err)
		}
	}()
	info, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", f.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	var mountID int
	for _, line := range strings.Split(string(info), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if key == "mnt_id" && ok {
			mountID, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if mountID <= 0 {
		t.Fatal("kernel fdinfo did not report a positive mount id")
	}
	if err := VerifyOpenFileMount(f, Mount{ID: mountID}); err != nil {
		t.Fatalf("matching descriptor mount id rejected: %v", err)
	}
	if err := VerifyOpenFileMount(f, Mount{ID: mountID + 1}); err == nil {
		t.Fatal("different mount id accepted")
	}
}
