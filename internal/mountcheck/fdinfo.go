package mountcheck

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

var (
	ErrDescriptorInfo          = errors.New("cannot read descriptor mount identity")
	ErrDescriptorMountMismatch = errors.New("opened file is not on the verified mount")
)

// VerifyOpenFileMount checks that file's kernel-reported mount ID matches a
// previously verified mountinfo entry. This catches a path being replaced by a
// different mount between mount verification and open. It does not lock the
// mount against remount/detach, prove provider/account identity, or guarantee
// filesystem immutability; callers must retain the descriptor and separately
// prevent remounts/writes at the OS/container layer.
func VerifyOpenFileMount(file *os.File, expected Mount) error {
	if expected.ID <= 0 {
		return ErrDescriptorInfo
	}
	id, err := MountID(file)
	if err != nil {
		return err
	}
	if id != expected.ID {
		return fmt.Errorf("%w: got %d want %d", ErrDescriptorMountMismatch, id, expected.ID)
	}
	return nil
}

// MountID returns the kernel's ID of the mount file was opened through.
func MountID(file *os.File) (int, error) {
	if file == nil {
		return 0, ErrDescriptorInfo
	}
	path := fmt.Sprintf("/proc/self/fdinfo/%d", file.Fd())
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrDescriptorInfo, err)
	}
	s := bufio.NewScanner(strings.NewReader(string(data)))
	for s.Scan() {
		key, value, ok := strings.Cut(s.Text(), ":")
		if !ok || key != "mnt_id" {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || id <= 0 {
			return 0, fmt.Errorf("%w: malformed mnt_id", ErrDescriptorInfo)
		}
		return id, nil
	}
	if err := s.Err(); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrDescriptorInfo, err)
	}
	return 0, fmt.Errorf("%w: mnt_id absent", ErrDescriptorInfo)
}
