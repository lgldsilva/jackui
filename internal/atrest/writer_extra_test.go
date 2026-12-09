package atrest

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"testing"
)

// memFile is a ContainerWriter with injectable failures, for the paths a real
// file cannot produce on demand.
type memFile struct {
	data     []byte
	writeErr error
	truncErr error
	syncErr  error
}

func (m *memFile) grow(n int64) {
	for int64(len(m.data)) < n {
		m.data = append(m.data, 0)
	}
}

func (m *memFile) WriteAt(p []byte, off int64) (int, error) {
	if m.writeErr != nil {
		return 0, m.writeErr
	}
	m.grow(off + int64(len(p)))
	copy(m.data[off:], p)
	return len(p), nil
}

func (m *memFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= int64(len(m.data)) {
		return 0, errors.New("short read")
	}
	n := copy(p, m.data[off:])
	if n < len(p) {
		return n, errors.New("short read")
	}
	return n, nil
}

func (m *memFile) Truncate(n int64) error {
	if m.truncErr != nil {
		return m.truncErr
	}
	if int64(len(m.data)) > n {
		m.data = m.data[:n]
		return nil
	}
	m.grow(n)
	return nil
}

func (m *memFile) Sync() error { return m.syncErr }

func TestCreateHeaderFailures(t *testing.T) {
	key := testKey(t, 1)
	if _, err := Create(&memFile{writeErr: errors.New("disk full")}, 10, key, key); err == nil {
		t.Fatal("header write failure accepted")
	}
	if _, err := Create(&memFile{truncErr: errors.New("no space")}, 10, key, key); err == nil {
		t.Fatal("truncate failure accepted")
	}
	if _, err := Create(&memFile{}, 10, []byte{1}, key); !errors.Is(err, ErrKey) {
		t.Fatalf("bad scope key: %v", err)
	}
	if _, err := Create(&memFile{}, -1, key, key); !errors.Is(err, ErrFormat) {
		t.Fatalf("negative size: %v", err)
	}
	// A nil file key is generated, not rejected.
	w, err := Create(&memFile{}, 10, key, nil)
	if err != nil {
		t.Fatalf("generated file key: %v", err)
	}
	if w.FileID() == ([16]byte{}) {
		t.Fatal("file id not set")
	}
}

func TestWriterSyncFailureBreaksWriter(t *testing.T) {
	key := testKey(t, 1)
	m := &memFile{syncErr: errors.New("io error")}
	w, err := Create(m, UnitSize, key, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt(pattern(UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); !errors.Is(err, ErrBroken) {
		t.Fatalf("Flush = %v, want ErrBroken", err)
	}
	if _, err := w.WriteAt([]byte{1}, 0); !errors.Is(err, ErrBroken) {
		t.Fatalf("write after break = %v, want ErrBroken", err)
	}
	if err := w.Close(); !errors.Is(err, ErrBroken) {
		t.Fatalf("Close after break = %v, want ErrBroken", err)
	}
}

func TestWriterUnitWriteFailureBreaksWriter(t *testing.T) {
	key := testKey(t, 1)
	m := &memFile{}
	w, err := Create(m, UnitSize, key, key)
	if err != nil {
		t.Fatal(err)
	}
	m.writeErr = errors.New("disk full")
	if _, err := w.WriteAt(pattern(UnitSize), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); !errors.Is(err, ErrBroken) {
		t.Fatalf("Flush = %v, want ErrBroken", err)
	}
}

func TestWriterRewriteDamagedSealedUnitFailsClosed(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	f, w := newContainer(t, size, scope, file)
	if _, err := w.WriteAt(pattern(size), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	at := UnitOffset(0, UnitSize) + NonceSize + 4
	if _, err := f.WriteAt([]byte{0xFF}, at); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteAt([]byte{1}, 8); !errors.Is(err, ErrDamage) {
		t.Fatalf("rewrite over damaged unit: %v, want ErrDamage", err)
	}
}

func TestAllZeroAndIsEncrypted(t *testing.T) {
	if !allZero(make([]byte, 8)) {
		t.Fatal("zero slice not detected")
	}
	if allZero([]byte{0, 0, 1}) {
		t.Fatal("non-zero slice reported zero")
	}
	if IsEncrypted([]byte("JEN")) {
		t.Fatal("short magic accepted")
	}
	if !IsEncrypted([]byte("JENC")) {
		t.Fatal("magic not detected")
	}
}

func TestReadSeekerClose(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "close-*")
	if err != nil {
		t.Fatal(err)
	}
	rs := NewReadSeeker(f, Header{}, [KeySize]byte{}, f)
	if err := rs.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := f.Stat(); err == nil {
		t.Fatal("underlying file still open")
	}
	if err := NewReadSeeker(f, Header{}, [KeySize]byte{}, nil).Close(); err != nil {
		t.Fatalf("Close without closer: %v", err)
	}
}

func TestMetadataRejectsUnknownVersionsAndBadJSON(t *testing.T) {
	scope := testKey(t, 1)
	metaKey, err := MetaKey(scope)
	if err != nil {
		t.Fatal(err)
	}
	badVersion, err := sealWithNonce(metaKey, []byte(`{"v":9}`), []byte(markerAAD))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenMarker(scope, badVersion); !errors.Is(err, ErrVersion) {
		t.Fatalf("marker version: %v", err)
	}
	badJSON, err := sealWithNonce(metaKey, []byte(`{`), []byte(markerAAD))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenMarker(scope, badJSON); !errors.Is(err, ErrFormat) {
		t.Fatal("marker json accepted")
	}
	idxVersion, err := sealWithNonce(metaKey, []byte(`{"v":9}`), []byte(indexAAD))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenIndex(scope, idxVersion); !errors.Is(err, ErrVersion) {
		t.Fatalf("index version: %v", err)
	}
	idxJSON, err := sealWithNonce(metaKey, []byte(`nope`), []byte(indexAAD))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenIndex(scope, idxJSON); !errors.Is(err, ErrFormat) {
		t.Fatal("index json accepted")
	}
	// A seal with nil entries must still open as an empty, non-nil map.
	raw, err := json.Marshal(index{Version: FormatVersion})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := sealWithNonce(metaKey, raw, []byte(indexAAD))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenIndex(scope, sealed); err != nil || got == nil {
		t.Fatalf("nil entries index: %v, %v", got, err)
	}
}

func TestTruncatedContainerReadsFail(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	size := int64(UnitSize)
	f, w := newContainer(t, size, scope, file)
	if _, err := w.WriteAt(pattern(size), 0); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(HeaderSize + 10); err != nil {
		t.Fatal(err)
	}
	if _, err := openPlain(t, f, scope).ReadAt(make([]byte, 4), 0); err == nil {
		t.Fatal("truncated container read succeeded")
	}
}

func TestReaderEmptyContainer(t *testing.T) {
	scope, file := testKey(t, 1), testKey(t, 2)
	f, _ := newContainer(t, 0, scope, file)
	rs := openPlain(t, f, scope)
	if rs.Size() != 0 {
		t.Fatalf("empty container size = %d", rs.Size())
	}
	if n, err := rs.ReadAt(nil, 0); n != 0 || err != nil {
		t.Fatalf("empty read = %d, %v", n, err)
	}
	if _, err := rs.ReadAt(make([]byte, 1), 0); !errors.Is(err, io.EOF) {
		t.Fatalf("read past empty container: %v", err)
	}
}
