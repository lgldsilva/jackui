package streamer

import (
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/merkle"
	"github.com/anacrolix/torrent/metainfo"
)

// A v2 torrent keeps the layers its info vouches for, and nothing else.
func TestProvenLayers(t *testing.T) {
	const pieceLength = merkle.BlockSize
	hashes := [][32]byte{{1}, {2}}
	root := merkle.RootWithPadHash(hashes, metainfo.HashForPiecePad(pieceLength))
	layer := string(hashes[0][:]) + string(hashes[1][:])
	infoBytes, err := bencode.Marshal(map[string]any{
		"name": "pack", "piece length": pieceLength, "meta version": 2,
		"file tree": map[string]any{"a.mkv": map[string]any{"": map[string]any{"length": 2 * pieceLength, "pieces root": string(root[:])}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: infoBytes, PieceLayers: map[string]string{string(root[:]): layer, "note": "secret"}}
	if got := provenLayers(mi); len(got) != 1 || got[string(root[:])] != layer {
		t.Errorf("layers = %q, want the file's only", got)
	}
	mi.PieceLayers[string(root[:])] = string(hashes[1][:]) + string(hashes[0][:])
	if got := provenLayers(mi); got != nil {
		t.Errorf("layers = %q, want none: they do not match the info", got)
	}
}
