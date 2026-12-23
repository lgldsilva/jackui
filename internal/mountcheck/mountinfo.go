// Package mountcheck provides fail-closed checks against Linux mountinfo.
// It does not mount, remount, or alter filesystem permissions.
//
// Only Parse is wired; the verification has no caller outside its own tests.
package mountcheck

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var (
	ErrInvalidPath        = errors.New("mount path must be a clean absolute path")
	ErrInvalidExpectation = errors.New("mount identity expectation is incomplete")
	ErrNotMounted         = errors.New("path is not an exact mount point")
	ErrNotReadOnly        = errors.New("mount is not read-only")
	ErrSubmountPresent    = errors.New("protected mount contains a nested mount")
	ErrWrongFSType        = errors.New("mount filesystem type does not match expected type")
	ErrWrongSource        = errors.New("mount source does not match expected source")
	ErrWrongRoot          = errors.New("mount root does not match expected root")
	ErrMountInfo          = errors.New("invalid mountinfo")
)

// Mount describes the fields needed to identify and assess one mountinfo row.
type Mount struct {
	ID       int
	ParentID int
	Root     string
	Point    string
	FSType   string
	Source   string
	ReadOnly bool
}

// Expectation identifies the configured mount, not just its containing
// directory. All fields are mandatory. Root and Source distinguish a target
// mount from an unrelated bind mount that happens to use the same filesystem
// type; operators must derive these from trusted mount configuration. Root is
// opaque because Linux pseudo-filesystems may use non-path root identifiers.
type Expectation struct {
	Point  string
	FSType string
	Source string
	Root   string
}

// VerifyReadOnlyMount checks an exact mountpoint, filesystem type, source and
// filesystem root, verifies ro in either per-mount or superblock options, and
// rejects any nested mount below the protected point. If entries are stacked
// at that exact path, every matching entry must pass; ambiguity fails closed.
// This is a point-in-time snapshot, not an atomic lock against remounts.
func VerifyReadOnlyMount(r io.Reader, expected Expectation) (Mount, error) {
	if !cleanAbsolute(expected.Point) {
		return Mount{}, ErrInvalidPath
	}
	if expected.Root == "" || expected.FSType == "" || expected.Source == "" {
		return Mount{}, ErrInvalidExpectation
	}
	mounts, err := Parse(r)
	if err != nil {
		return Mount{}, err
	}
	var found []Mount
	for _, m := range mounts {
		if isSubmount(expected.Point, m.Point) {
			return Mount{}, fmt.Errorf("%w: %s", ErrSubmountPresent, m.Point)
		}
		if m.Point == expected.Point {
			found = append(found, m)
		}
	}
	if len(found) == 0 {
		return Mount{}, ErrNotMounted
	}
	selected := found[len(found)-1]
	for _, m := range found {
		if err := verifyIdentity(m, expected); err != nil {
			return Mount{}, err
		}
		if !m.ReadOnly {
			return Mount{}, fmt.Errorf("%w: mount id %d", ErrNotReadOnly, m.ID)
		}
	}
	return selected, nil
}

func verifyIdentity(m Mount, expected Expectation) error {
	if m.FSType != expected.FSType {
		return fmt.Errorf("%w: got %q want %q", ErrWrongFSType, m.FSType, expected.FSType)
	}
	if m.Source != expected.Source {
		return fmt.Errorf("%w: got %q want %q", ErrWrongSource, m.Source, expected.Source)
	}
	if m.Root != expected.Root {
		return fmt.Errorf("%w: got %q want %q", ErrWrongRoot, m.Root, expected.Root)
	}
	return nil
}

func isSubmount(root, point string) bool {
	rel, err := filepath.Rel(root, point)
	if err != nil || rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// VerifyProcMount checks /proc/self/mountinfo against a complete expectation.
func VerifyProcMount(expected Expectation) (Mount, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return Mount{}, fmt.Errorf("open /proc/self/mountinfo: %w", err)
	}
	mount, verifyErr := VerifyReadOnlyMount(f, expected)
	closeErr := f.Close()
	if closeErr != nil {
		return Mount{}, fmt.Errorf("close /proc/self/mountinfo: %w", closeErr)
	}
	return mount, verifyErr
}

// Parse reads the Linux mountinfo format. Any malformed row aborts the parse;
// callers must not treat partial results as a successful health check.
func Parse(r io.Reader) ([]Mount, error) {
	s := bufio.NewScanner(r)
	// Mountinfo rows can contain long option/source fields; retain a bounded but
	// generous ceiling and fail closed if a row exceeds it.
	s.Buffer(make([]byte, 4096), 1<<20)
	var out []Mount
	for lineNo := 1; s.Scan(); lineNo++ {
		m, err := parseLine(s.Text())
		if err != nil {
			return nil, fmt.Errorf("%w at line %d: %v", ErrMountInfo, lineNo, err)
		}
		out = append(out, m)
	}
	if err := s.Err(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMountInfo, err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: empty mount table", ErrMountInfo)
	}
	return out, nil
}

func parseLine(line string) (Mount, error) {
	fields := strings.Fields(line)
	separator := -1
	for i, field := range fields {
		if field == "-" {
			separator = i
			break
		}
	}
	if separator < 6 || len(fields) < separator+4 {
		return Mount{}, errors.New("missing required fields or separator")
	}
	m, err := parseMountFields(fields)
	if err != nil {
		return Mount{}, err
	}
	mountOpts, err := optionReadOnly(fields[5])
	if err != nil {
		return Mount{}, fmt.Errorf("invalid mount options: %w", err)
	}
	m.FSType = fields[separator+1]
	m.Source, err = unescape(fields[separator+2])
	if err != nil {
		return Mount{}, fmt.Errorf("invalid source: %w", err)
	}
	superOpts, err := optionReadOnly(fields[separator+3])
	if err != nil {
		return Mount{}, fmt.Errorf("invalid super options: %w", err)
	}
	m.ReadOnly = mountOpts || superOpts
	return m, nil
}

// parseMountFields reads the first five fields of a mountinfo line: mount
// id, parent id, device number, filesystem root and mount point.
func parseMountFields(fields []string) (Mount, error) {
	id, err := strconv.Atoi(fields[0])
	if err != nil || id <= 0 {
		return Mount{}, errors.New("invalid mount id")
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil || parent < 0 {
		return Mount{}, errors.New("invalid parent mount id")
	}
	major, minor, ok := strings.Cut(fields[2], ":")
	if !ok || !validDeviceNumber(major) || !validDeviceNumber(minor) {
		return Mount{}, errors.New("invalid device number")
	}
	root, err := unescape(fields[3])
	if err != nil || root == "" {
		return Mount{}, errors.New("invalid filesystem root")
	}
	point, err := unescape(fields[4])
	if err != nil || !cleanAbsolute(point) {
		return Mount{}, errors.New("invalid mount point")
	}
	return Mount{ID: id, ParentID: parent, Root: root, Point: point}, nil
}

func validDeviceNumber(value string) bool {
	if value == "" {
		return false
	}
	_, err := strconv.ParseUint(value, 10, 32)
	return err == nil
}

func optionReadOnly(raw string) (bool, error) {
	var ro, rw bool
	for _, option := range strings.Split(raw, ",") {
		switch option {
		case "ro":
			ro = true
		case "rw":
			rw = true
		}
	}
	if ro && rw {
		return false, errors.New("contradictory ro and rw options")
	}
	return ro, nil
}

// Linux mountinfo escapes space, tab, newline and backslash as octal \XYZ.
func unescape(value string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '\\' {
			b.WriteByte(value[i])
			continue
		}
		if i+3 >= len(value) || value[i+1] < '0' || value[i+1] > '7' || value[i+2] < '0' || value[i+2] > '7' || value[i+3] < '0' || value[i+3] > '7' {
			return "", errors.New("malformed octal escape")
		}
		v, err := strconv.ParseUint(value[i+1:i+4], 8, 8)
		if err != nil {
			return "", err
		}
		switch byte(v) {
		case ' ', '\t', '\n', '\\':
			b.WriteByte(byte(v))
		default:
			return "", errors.New("unsupported mountinfo escape")
		}
		i += 3
	}
	return b.String(), nil
}

func cleanAbsolute(path string) bool {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if part == ".." {
			return false
		}
	}
	return true
}
