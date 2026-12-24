package downloads

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Whoever knows an open ntfy topic can read it.
func TestSendNtfyLogHidesTheTopic(t *testing.T) {
	for base, cause := range map[string]string{"http://127.0.0.1:1": "connection refused", "http://h:bad": "invalid port"} {
		var out bytes.Buffer
		log.SetOutput(&out)
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		w := &Worker{ntfyBaseURL: base, ntfyTopic: "SECRETTOPIC", ntfyClient: &http.Client{}}
		w.sendNtfy(ctx, "t", "b", "")
		cancel()
		log.SetOutput(os.Stderr)
		if got := out.String(); strings.Contains(got, "SECRETTOPIC") || !strings.Contains(got, cause) {
			t.Errorf("%s: log = %q, want %q without the topic", base, got, cause)
		}
	}
}
