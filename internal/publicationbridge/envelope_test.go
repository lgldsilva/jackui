package publicationbridge

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// A cached .torrent whose ENVELOPE (not hashed) is refused around the
// origin's own info dict is a local cache problem the operator can fix by
// rewriting the file: ErrNoMetainfo, not the terminal ErrSourceMismatch.
func TestAnEnvelopeOnlyRefusalIsNotTerminal(t *testing.T) {
	fx := buildFixture(t, 15)
	mi, err := metainfo.Load(bytes.NewReader(fx.doc))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := bencode.Marshal(map[string]any{"info": bencode.Bytes(mi.InfoBytes), "piece layers": map[string]string{"a": "b"}}) // non-empty: v2 data
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fx.metaDir, fx.hash.HexString()+".torrent"), doc, 0o600); err != nil {
		t.Fatal(err)
	}
	s := fx.stager(t, nil)
	_, err = open(withTimeout(t), s, ref)
	if !errors.Is(err, ErrNoMetainfo) || errors.Is(err, publicationintent.ErrSourceMismatch) {
		t.Fatalf("err=%v, want ErrNoMetainfo and not ErrSourceMismatch", err)
	}
}
