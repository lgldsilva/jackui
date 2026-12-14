package handlers

import (
	"encoding/json"
	"github.com/lgldsilva/jackui/internal/config"
	"testing"
)

func TestRestrictedMountNeedsRecipient(t *testing.T) {
	for _, body := range []string{`{"name":"Home","path":"/movies","restricted":true}`, `{"name":"Home","path":"/movies","restricted":true,"allowedUsers":[]}`} {
		var m config.ExternalMount
		if err := json.Unmarshal([]byte(body), &m); err != nil {
			t.Fatal(err)
		}
		if validateMounts([]config.ExternalMount{m}) == "" {
			t.Fatal("empty restricted mount would be public")
		}
	}
}
