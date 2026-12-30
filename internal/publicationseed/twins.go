package publicationseed

import "github.com/anacrolix/torrent/metainfo"

// Only paths from the current handle count. A link can refer to another
// owner's copy, and the handle can outlive the links that supplied its files.
type twinScan struct {
	wanted  map[metainfo.Hash][]int64
	pending map[metainfo.Hash]map[string]int64
	seeder  Seeder
}

func (t twinScan) checked(st linkState, err error) {
	files := t.pending[st.hash]
	if size, ok := files[st.row.FilePath]; !ok || size != st.row.FileSize {
		return
	}
	delete(files, st.row.FilePath)
	if err != nil {
		t.withdraw(st.hash)
	}
}

func (t twinScan) withdraw(hash metainfo.Hash) {
	delete(t.pending, hash)
	delete(t.wanted, hash)
	t.seeder.WithdrawTwin(hash)
}

func (t twinScan) finish(lstat statFunc) {
	for hash, files := range t.pending {
		for path, size := range files {
			if checkFile(path, size, lstat) != nil {
				t.withdraw(hash)
				break
			}
		}
	}
	t.seeder.SyncTwins(t.wanted)
}
