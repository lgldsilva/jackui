package streamer

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

// Who may not see the cached file gets their own trackers, the public ones of a
// public torrent, each once, and no other field.
func TestOpenMetainfoWithTrackers(t *testing.T) {
	const secret, own = "0123456789abcdef", "https://own.example/announce"
	public := publicTrackers[0][0]
	for name, tc := range map[string]struct {
		private bool
		callers []string
		want    [][]string
	}{
		"public":            {false, []string{own, own, public}, [][]string{{own}, {public}}},
		"public, hash only": {false, nil, [][]string{{public}}},
		"private":           {true, []string{own}, [][]string{{own}}},
		"private, no own":   {true, nil, nil},
	} {
		s, err := NewOfflineForTesting(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		info := metainfo.Info{Name: "pack", PieceLength: 16384, Length: 1, Pieces: make([]byte, 20), Private: &tc.private}
		mi := metainfo.MetaInfo{
			Announce:     "https://t.example/" + secret,
			AnnounceList: [][]string{{"https://t.example/" + secret}, {public}, {public}},
			Comment:      secret, CreatedBy: secret, Encoding: secret,
			UrlList: []string{"https://seed.example/" + secret},
		}
		if mi.InfoBytes, err = bencode.Marshal(info); err != nil {
			t.Fatal(err)
		}
		var doc bytes.Buffer
		if err := mi.Write(&doc); err != nil {
			t.Fatal(err)
		}
		h := mi.HashInfoBytes()
		if err := os.WriteFile(s.MetainfoPath(h), doc.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := s.OpenMetainfoWithTrackers(t.Context(), h, tc.callers)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var out bytes.Buffer
		_, err = out.ReadFrom(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), secret) {
			t.Errorf("%s: the cached secret was served", name)
		}
		got, err := metainfo.Load(&out)
		if err != nil {
			t.Fatal(err)
		}
		if got.HashInfoBytes() != h || !reflect.DeepEqual([][]string(got.AnnounceList), tc.want) {
			t.Errorf("%s: trackers = %q, want %q", name, got.AnnounceList, tc.want)
		}
	}
}
