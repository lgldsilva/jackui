package handlers

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/dbtest"
	"github.com/lgldsilva/jackui/internal/local"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transfer"
)

func addPendingPromoteRow(t *testing.T, pending *transfer.Store, id int, src, dst string) {
	t.Helper()
	payload, _ := json.Marshal(promotePayload{DownloadID: id})
	if _, err := pending.Add(context.Background(), transfer.Pending{Kind: "promote", Src: src, Dst: dst, Payload: string(payload)}); err != nil {
		t.Fatal(err)
	}
}

func pendingCount(t *testing.T, pending *transfer.Store) int {
	t.Helper()
	list, err := pending.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(list)
}

// Review 🔴: an interrupted promote into an encrypted mount resumed at boot by
// os.MkdirAll + os.Rename, putting plaintext names and bytes into the
// protected tree. It now resumes through the name layer.
func TestReconcileEncryptedPromoteSeals(t *testing.T) {
	store := hgAStore(t)
	pending, err := transfer.OpenStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	vault := t.TempDir()
	d := hgACompletedDownload(t, store, t.TempDir(), "movie.mkv")
	dst := filepath.Join(vault, "Movies", "movie.mkv")
	addPendingPromoteRow(t, pending, d.ID, d.FilePath, dst)

	// Without a key store the intent survives for a later boot.
	b := local.NewBrowser([]config.ExternalMount{{Name: "Vault", Path: vault, Encrypt: true}})
	tr := transfer.New()
	ReconcilePendingTransfers(pending, tr, store, streamer.NewForTesting(), b)
	if pendingCount(t, pending) != 1 {
		t.Fatal("intent dropped without a key store")
	}

	mc := &memCrypto{root: vault, files: map[string][]byte{}}
	b.SetCrypto(mc)
	ReconcilePendingTransfers(pending, tr, store, streamer.NewForTesting(), b)
	deadline := time.Now().Add(3 * time.Second)
	for pendingCount(t, pending) != 0 && time.Now().Before(deadline) {
		<-time.After(5 * time.Millisecond)
	}
	if string(mc.files["Movies/movie.mkv"]) != "payload" {
		t.Fatalf("sealed = %v", mc.files)
	}
	if entries, _ := os.ReadDir(vault); len(entries) != 0 {
		t.Fatalf("raw writes in the encrypted mount: %v", entries)
	}
	if _, err := os.Stat(d.FilePath); !os.IsNotExist(err) {
		t.Fatal("plaintext source kept")
	}
	got, _ := store.Get(context.Background(), 0, d.ID)
	if got == nil || got.FilePath != dst {
		t.Fatalf("row not re-pointed: %+v", got)
	}
}

// The source already sealed away (copy finished before the crash): the row is
// re-pointed and the intent cleared, judged by the name layer.
func TestReconcileEncryptedPromoteAlreadyDone(t *testing.T) {
	store := hgAStore(t)
	pending, err := transfer.OpenStore(dbtest.NewDB(t))
	if err != nil {
		t.Fatal(err)
	}
	vault := t.TempDir()
	d := hgACompletedDownload(t, store, t.TempDir(), "movie.mkv")
	_ = os.Remove(d.FilePath)
	dst := filepath.Join(vault, "movie.mkv")
	addPendingPromoteRow(t, pending, d.ID, d.FilePath, dst)
	b := local.NewBrowser([]config.ExternalMount{{Name: "Vault", Path: vault, Encrypt: true}})
	b.SetCrypto(&memCrypto{root: vault, files: map[string][]byte{"movie.mkv": []byte("payload")}})
	ReconcilePendingTransfers(pending, transfer.New(), store, streamer.NewForTesting(), b)
	if pendingCount(t, pending) != 0 {
		t.Fatal("finished intent kept")
	}
	got, _ := store.Get(context.Background(), 0, d.ID)
	if got == nil || got.FilePath != dst {
		t.Fatalf("row not re-pointed: %+v", got)
	}
}
