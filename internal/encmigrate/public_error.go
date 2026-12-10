package encmigrate

import "fmt"

// fileError is one file that failed to migrate. Its message carries OS and
// key-store detail (absolute host paths included) and is only for the server
// log; PublicSummary is what the job row and the admin UI get.
type fileError struct {
	rel string
	err error
}

func (e *fileError) Error() string { return e.rel + ": " + e.err.Error() }
func (e *fileError) Unwrap() error { return e.err }

// maxPublicRel bounds the file name echoed in a summary.
const maxPublicRel = 200

// PublicSummary renders a migration failure for the job row: a count and the
// first failed file (relative to the mount), never the underlying error text.
func PublicSummary(err error) string {
	if err == nil {
		return ""
	}
	var failed []*fileError
	collectFileErrors(err, &failed)
	if len(failed) == 0 {
		return "migration failed; see the server log"
	}
	rel := []rune(failed[0].rel)
	if len(rel) > maxPublicRel {
		rel = append(rel[:maxPublicRel], '…')
	}
	return fmt.Sprintf("%d file(s) could not be migrated (first: %s); see the server log", len(failed), string(rel))
}

func collectFileErrors(err error, out *[]*fileError) {
	switch e := err.(type) {
	case *fileError:
		*out = append(*out, e)
	case interface{ Unwrap() []error }:
		for _, inner := range e.Unwrap() {
			collectFileErrors(inner, out)
		}
	case interface{ Unwrap() error }:
		if inner := e.Unwrap(); inner != nil {
			collectFileErrors(inner, out)
		}
	}
}
