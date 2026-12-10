package local

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	lb "github.com/lgldsilva/jackui/internal/local"
)

// In-memory implementation of the mutating MountCrypto methods for encFS. A
// directory exists when it was ensured, declared in dirs, or holds a file.

func (e *encFS) isDirLocked(rel string) bool {
	if rel == "." || rel == "" || e.dirs[rel] || e.ensured[rel] {
		return true
	}
	for name := range e.files {
		if strings.HasPrefix(name, rel+"/") {
			return true
		}
	}
	return false
}

func (e *encFS) Stat(abs string) (lb.CryptoEntry, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rel := e.rel(abs)
	if data, ok := e.files[rel]; ok {
		return lb.CryptoEntry{Name: path.Base(rel), Size: int64(len(data))}, nil
	}
	if e.isDirLocked(rel) {
		return lb.CryptoEntry{Name: path.Base(rel), IsDir: true}, nil
	}
	return lb.CryptoEntry{}, &fs.PathError{Op: "stat", Path: rel, Err: fs.ErrNotExist}
}

func (e *encFS) Rename(src, dst string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	from, to := e.rel(src), e.rel(dst)
	if _, ok := e.files[to]; ok || e.isDirLocked(to) {
		return fs.ErrExist
	}
	if data, ok := e.files[from]; ok {
		delete(e.files, from)
		e.files[to] = data
		e.renames = append(e.renames, from+"->"+to)
		return nil
	}
	if !e.isDirLocked(from) {
		return fs.ErrNotExist
	}
	for name, data := range e.files {
		if strings.HasPrefix(name, from+"/") {
			delete(e.files, name)
			e.files[to+strings.TrimPrefix(name, from)] = data
		}
	}
	delete(e.dirs, from)
	e.dirs[to] = true
	e.renames = append(e.renames, from+"->"+to)
	return nil
}

func (e *encFS) Remove(abs string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.failRemove {
		return errors.New("crypto: remove failed")
	}
	rel := e.rel(abs)
	if _, ok := e.files[rel]; ok {
		delete(e.files, rel)
		return nil
	}
	if !e.isDirLocked(rel) {
		return fs.ErrNotExist
	}
	for name := range e.files {
		if strings.HasPrefix(name, rel+"/") {
			delete(e.files, name)
		}
	}
	delete(e.dirs, rel)
	delete(e.ensured, rel)
	return nil
}

func (e *encFS) SealFrom(_ context.Context, abs string, src lb.SealSource) error {
	// Like the real namespace: an existing target is refused BEFORE any byte
	// of src is consumed (callers rely on it to resume).
	e.mu.Lock()
	_, exists := e.files[e.rel(abs)]
	e.mu.Unlock()
	if exists {
		return fs.ErrExist
	}
	data, err := io.ReadAll(io.LimitReader(src.R, src.Size+1))
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rel := e.rel(abs)
	if e.failWrite {
		return errors.New("crypto: write failed")
	}
	if int64(len(data)) != src.Size {
		return fmt.Errorf("size mismatch %d/%d", len(data), src.Size)
	}
	if src.OnBytes != nil {
		src.OnBytes(int64(len(data)))
	}
	e.files[rel] = data
	e.written[rel] = data
	return nil
}

// listTree is the directory-aware List used when tree is set: direct
// children of rel (files and subdirectories).
func (e *encFS) listTree(rel string) []lb.CryptoEntry {
	prefix := ""
	if rel != "." && rel != "" {
		prefix = rel + "/"
	}
	seen := map[string]lb.CryptoEntry{}
	for name, data := range e.files {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			seen[rest[:i]] = lb.CryptoEntry{Name: rest[:i], IsDir: true}
			continue
		}
		seen[rest] = lb.CryptoEntry{Name: rest, Size: int64(len(data))}
	}
	for d := range e.dirs {
		if strings.HasPrefix(d, prefix) && !strings.Contains(strings.TrimPrefix(d, prefix), "/") {
			seen[strings.TrimPrefix(d, prefix)] = lb.CryptoEntry{Name: strings.TrimPrefix(d, prefix), IsDir: true}
		}
	}
	out := make([]lb.CryptoEntry, 0, len(seen))
	for _, ce := range seen {
		out = append(out, ce)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
