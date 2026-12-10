//go:build e2e

package e2e

import (
	"os"
	"strings"
	"testing"
)

// fixtureMountName returns the mount name of an E2E_*_MOUNT fixture
// ("<name>:<host dir>"), or "" when the stack does not declare it.
func fixtureMountName(key string) string {
	name, _, ok := strings.Cut(os.Getenv(key), ":")
	if !ok {
		return ""
	}
	return name
}

// TestEncRoutes covers the at-rest admin surface (/api/enc/*: status,
// migration, rotation jobs, audit). Nothing here starts a migration or a
// rotation: the probes stop at validation, unknown ids and read-only views.
func TestEncRoutes(t *testing.T) {
	cases := []routeCase{
		{method: "GET", path: "/api/enc/status", want: 200},
		{method: "GET", path: "/api/enc/migration", want: 200},
		{method: "POST", path: "/api/enc/migration", body: `{}`, want: 400},
		{method: "POST", path: "/api/enc/migration", body: `{"mount":"e2e-no-such-mount"}`, want: 400},
		{method: "POST", path: "/api/enc/migration/pause", body: `{}`, want: 400},
		// Pausing a mount with no job is idempotent: it reports idle.
		{method: "POST", path: "/api/enc/migration/pause", body: `{"mount":"e2e-no-such-mount"}`, want: 200},
		{method: "GET", path: "/api/enc/migration?mount=e2e-no-such-mount&legacy=1", want: 400},
		{method: "POST", path: "/api/enc/rotate", body: `{}`, want: 400},
		{method: "POST", path: "/api/enc/rotate", body: `{"mount":"e2e-no-such-mount"}`, want: 400},
		{method: "GET", path: "/api/enc/jobs/" + bogusID, want: 404},
		{method: "POST", path: "/api/enc/jobs/" + bogusID + "/pause", want: 404},
		{method: "POST", path: "/api/enc/jobs/" + bogusID + "/resume", want: 404},
		{method: "GET", path: "/api/enc/audit", want: 200},
	}
	if sealed := fixtureMountName("E2E_ENCRYPTED_MOUNT"); sealed != "" {
		cases = append(cases,
			routeCase{method: "GET", path: "/api/enc/migration?mount=" + sealed, want: 200},
			// The legacy count walks the encrypted fixture: nothing plaintext there.
			routeCase{method: "GET", path: "/api/enc/migration?mount=" + sealed + "&legacy=1", want: 200},
			routeCase{method: "GET", path: "/api/enc/audit?mount=" + sealed + "&limit=5", want: 200},
		)
	}
	if plain := fixtureMountName("E2E_PLAIN_MOUNT"); plain != "" {
		cases = append(cases,
			routeCase{method: "POST", path: "/api/enc/migration", body: `{"mount":"` + plain + `"}`, want: 400},
			routeCase{method: "POST", path: "/api/enc/rotate", body: `{"mount":"` + plain + `"}`, want: 400},
		)
	}
	runRoutes(t, cases)
}

// TestShareRoutes covers /api/local/shares*. Shares exist only on encrypted
// mounts with per-user folders: elsewhere the owner routes answer the 409
// contract codes, and the recipient list is reachable by any user.
func TestShareRoutes(t *testing.T) {
	cases := []routeCase{
		{method: "GET", path: "/api/local/shares/shared-with-me", want: 200},
		{method: "POST", path: "/api/local/shares", body: `{}`, want: 400},
		{method: "GET", path: "/api/local/shares?mount=e2e-no-such-mount&path=x", want: 409},
		{method: "GET", path: "/api/local/shares/recipients?mount=e2e-no-such-mount", want: 409},
		{method: "DELETE", path: "/api/local/shares/" + bogusID, want: 404},
	}
	if plain := fixtureMountName("E2E_PLAIN_MOUNT"); plain != "" {
		cases = append(cases, routeCase{method: "GET", path: "/api/local/shares/recipients?mount=" + plain, want: 409})
	}
	if sealed := fixtureMountName("E2E_ENCRYPTED_MOUNT"); sealed != "" {
		// The encrypted fixture has no per-user folders: share_target_not_per_user.
		cases = append(cases, routeCase{method: "GET", path: "/api/local/shares?mount=" + sealed + "&path=x", want: 409})
	}
	runRoutes(t, cases)
}
