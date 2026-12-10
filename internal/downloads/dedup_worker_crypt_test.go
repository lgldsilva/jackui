package downloads

import (
	"context"
	"path/filepath"
	"testing"
)

// T029: no dedup link across encryption settings — neither a row headed for an
// encrypted destination, nor a candidate stored inside an encrypted mount.
func TestLinkMatch_NeverCrossesEncryption(t *testing.T) {
	s := newTestStore(t)
	data := make([]byte, 2*1024)
	for i := range data {
		data[i] = byte(i % 241)
	}
	pc := pieceCheckOver(data, 1024)
	size := int64(len(data))
	enc := t.TempDir()
	w := &Worker{store: s}
	w.SetEncryptionResolver(&fakeEncResolver{root: enc, sink: newFakeSink(t)})

	// A plaintext candidate exists, but the new row's destination is encrypted.
	if _, err := s.CreateLinked(context.Background(), Download{UserID: 4, InfoHash: "orig", Magnet: "m"}, writeTmp(t, data), size); err != nil {
		t.Fatal(err)
	}
	if w.linkMatch(&Download{UserID: 4, InfoHash: "new", Magnet: "m", DestBase: enc}, size, pc) {
		t.Fatal("an encrypted destination was satisfied by a plaintext link")
	}
	// The same row with a plaintext destination links normally.
	if !w.linkMatch(&Download{UserID: 4, InfoHash: "new2", Magnet: "m", DestBase: t.TempDir()}, size, pc) {
		t.Fatal("plaintext → plaintext link regressed")
	}

	// A candidate whose path lies in the encrypted mount is never linked to.
	if _, err := s.CreateLinked(context.Background(), Download{UserID: 5, InfoHash: "orig", Magnet: "m"}, filepath.Join(enc, "x.bin"), size); err != nil {
		t.Fatal(err)
	}
	if w.linkMatch(&Download{UserID: 5, InfoHash: "new", Magnet: "m"}, size, pc) {
		t.Fatal("linked into an encrypted mount")
	}
}
