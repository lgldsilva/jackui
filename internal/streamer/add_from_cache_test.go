package streamer

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/metainfo"
)

func TestAddFromCacheRejectsInvalidOrMissingHash(t *testing.T) {
	s := &Streamer{metainfoDir: t.TempDir()}
	for _, hash := range []string{"", strings.Repeat("a", 40) + "&tr=bad", strings.Repeat("0", 40), strings.Repeat("a", 40)} {
		if got, err := s.AddFromCache(t.Context(), hash); got != nil || !errors.Is(err, errTorrentGone) {
			t.Errorf("unexpected cache result %v %v", got, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.AddFromCache(ctx, strings.Repeat("a", 40)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestAddFromCacheRejectsBrokenMetainfo(t *testing.T) {
	s := &Streamer{metainfoDir: t.TempDir()}
	valid := tinyMetainfo(t)
	wrong := metainfo.HashBytes([]byte("another torrent"))
	f, err := os.Create(s.metainfoPath(wrong))
	if err != nil {
		t.Fatal(err)
	}
	if err := valid.Write(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddFromCache(t.Context(), wrong.HexString()); !errors.Is(err, ErrSourceMismatch) {
		t.Fatalf("wrong torrent: %v", err)
	}
	if err := os.WriteFile(s.metainfoPath(wrong), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddFromCache(t.Context(), wrong.HexString()); !errors.Is(err, errTorrentGone) {
		t.Fatalf("unreadable torrent: %v", err)
	}
	bad := &metainfo.MetaInfo{InfoBytes: []byte("i1e")}
	if err := s.SaveMetainfo(bad); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddFromCache(t.Context(), bad.HashInfoBytes().HexString()); err == nil {
		t.Fatal("invalid info dictionary was accepted")
	}
}
