package downloads

func (p AddParams) validateOnlyNewFiles() error {
	if p.Priority != "" || p.QueueTop || p.UpLimit != nil || p.DownLimit != nil {
		return InvalidAddError("onlyNew cannot change torrent priority, queue position or rate limits")
	}
	for _, f := range p.Files {
		if f.Index < 0 && len(p.Files) != 1 {
			return InvalidAddError("onlyNew requires an auto or whole-torrent selection to be the sole file")
		}
	}
	return nil
}

// missingFiles runs after lockForAdd has serialized additions and taken
// every row for this owner and hash. Never mutate the caller's slice.
func (l *lockedRows) missingFiles(files []AddFile) []AddFile {
	if len(l.torrent) > 0 && files[0].Index < 0 {
		return nil
	}
	seen := make(map[int]bool, len(l.torrent)+len(files))
	for _, row := range l.torrent {
		if row.FileIndex < 0 {
			return nil
		}
		seen[row.FileIndex] = true
	}
	out := make([]AddFile, 0, len(files))
	for _, f := range files {
		if !seen[f.Index] {
			seen[f.Index] = true
			out = append(out, f)
		}
	}
	return out
}
