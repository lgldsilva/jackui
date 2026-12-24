package downloader

import (
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/config"
)

// A password typed in the client's address must not come back in the error,
// which POST /api/download answers with.
func TestAddMagnet_ErrorHidesTheAddressPassword(t *testing.T) {
	addresses := map[string]string{
		"bad escape": "http://admin:S3CR%zzET@qb:8080",
		"bad port":   "http://admin:S3CRET@qb:bad",
		"refused":    "http://admin:S3CRET@127.0.0.1:1",
	}
	for name, addr := range addresses {
		for _, c := range []Client{
			NewQBittorrent(config.DownloadClient{URL: addr}),
			NewTransmission(config.DownloadClient{URL: addr}),
		} {
			t.Run(c.Type()+" "+name, func(t *testing.T) {
				for _, err := range []error{c.AddMagnet("magnet:?xt=x", ""), c.AddTorrentURL("http://i/x.torrent", "")} {
					if err == nil || strings.Contains(err.Error(), "S3CR") {
						t.Errorf("error = %v, want one without the password", err)
					}
				}
			})
		}
	}
}

// The logged-in client posts to the same address again.
func TestQBittorrentPost_ErrorHidesTheAddressPassword(t *testing.T) {
	q := NewQBittorrent(config.DownloadClient{URL: "http://admin:S3CR%zzET@qb:8080"})
	q.loggedIn = true
	if err := q.AddMagnet("magnet:?xt=x", ""); err == nil || strings.Contains(err.Error(), "S3CR") {
		t.Errorf("error = %v, want one without the password", err)
	}
}
