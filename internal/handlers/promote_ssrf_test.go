package handlers

import "testing"

// TestSSRFGuards locks the /convert/torrent-to-magnet scheme guard: only
// http/https. The address policy is netguard's (see convert_ssrf_test.go).
func TestSSRFGuards(t *testing.T) {
	if err := validateFetchScheme("file:///etc/passwd"); err == nil {
		t.Error("file:// scheme should be rejected")
	}
	if err := validateFetchScheme("gopher://x/"); err == nil {
		t.Error("gopher:// scheme should be rejected")
	}
	if err := validateFetchScheme("http://192.168.1.50/x.torrent"); err != nil {
		t.Errorf("http should be allowed: %v", err)
	}
	if err := validateFetchScheme("https://tracker.example/x.torrent"); err != nil {
		t.Errorf("https should be allowed: %v", err)
	}

}
