//go:build unix

package atrestfs

import (
	"syscall"
	"testing"
)

func TestIdentityRefusesNonRegularFile(t *testing.T) {
	ns, _ := testNamespace(t)
	disk, err := ns.EnsureFile("fifo")
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(disk, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if _, err := ns.Identity("fifo"); err == nil {
		t.Fatal("fifo accepted")
	}
}
