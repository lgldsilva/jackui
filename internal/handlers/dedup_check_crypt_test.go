package handlers

import (
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/local"
)

// T029: download dedup never offers, nor links to, a file on an encrypted
// mount (a linked row is served by its raw path).
func TestDedupSkipsEncryptedMounts(t *testing.T) {
	plain, vault := t.TempDir(), t.TempDir()
	b := local.NewBrowser([]config.ExternalMount{{Name: "Plain", Path: plain}, {Name: "Vault", Path: vault, Encrypt: true}})
	idx := map[int64][]catalogCand{
		7: {{absPath: filepath.Join(vault, "a.mkv")}, {absPath: filepath.Join(plain, "a.mkv")}},
		9: {{absPath: filepath.Join(vault, "b.mkv")}},
	}
	dropEncryptedCandidates(idx, b)
	if len(idx[7]) != 1 || idx[7][0].absPath != filepath.Join(plain, "a.mkv") {
		t.Fatalf("idx[7] = %+v", idx[7])
	}
	if _, ok := idx[9]; ok {
		t.Fatal("an all-encrypted size bucket survived")
	}
	dropEncryptedCandidates(idx, nil) // nil browser is a no-op

	if _, err := resolveLinkTarget(b, "", dedupLinkItem{FileIndex: 0, Mount: "Vault", RelPath: "a.mkv"}); err != errLinkEncrypted {
		t.Fatalf("link into encrypted mount = %v", err)
	}
	cands := map[int64][]catalogCand{}
	addMountCandidates(t.Context(), cands, b, "", map[int64]bool{7: true})
	for _, list := range cands {
		for _, c := range list {
			if c.mount == "Vault" {
				t.Fatal("encrypted mount walked for dedup candidates")
			}
		}
	}
}
