package main

import "testing"

func TestDownloadsInCache(t *testing.T) {
	for dir, want := range map[string]bool{"": true, "/data/streams/": true, "/data/downloads": false} {
		if got := downloadsInCache(dir, "/data/streams"); got != want {
			t.Errorf("downloadsInCache(%q) = %v, want %v", dir, got, want)
		}
	}
}
