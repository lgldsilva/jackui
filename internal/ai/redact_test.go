package ai

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// The benchmark shows this error to the admin and stores it.
func TestChat_ErrorHidesTheAddressPassword(t *testing.T) {
	c := &Client{http: &http.Client{}}
	for _, base := range []string{"http://u:S3CR%zzET@h/v1", "http://u:S3CRET@127.0.0.1:1/v1"} {
		if _, _, _, err := c.chat(context.Background(), Slot{BaseURL: base}, "s", "u", false); err == nil || strings.Contains(err.Error(), "S3CR") {
			t.Errorf("chat(%q) error = %v, want one without the password", base, err)
		}
	}
}
