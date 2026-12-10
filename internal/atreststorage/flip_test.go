package atreststorage

import "io"

// flipAt inverts one byte in place. Writing a constant instead left the byte
// unchanged whenever the random ciphertext already held it (1 run in 256),
// which made the damage tests flaky.
func flipAt(f interface {
	io.ReaderAt
	io.WriterAt
}, off int64) (int, error) {
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, off); err != nil {
		return 0, err
	}
	return f.WriteAt([]byte{b[0] ^ 0xFF}, off)
}
