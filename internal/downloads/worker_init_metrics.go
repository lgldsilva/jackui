package downloads

import (
	"context"
	"errors"

	"github.com/lgldsilva/jackui/internal/metrics/events"
)

// initOutcome is what a failed init did to its torrent's rows.
type initOutcome int

const (
	initOutcomeNone   initOutcome = iota // row no longer pending (cancelled/removed)
	initOutcomeRetry                     // back in the queue, tried again after a wait
	initOutcomeFailed                    // retries exhausted: row marked failed
)

// recordInitOutcome exports one init-failure event. A cancelled ctx is a
// shutdown (Worker.Stop) or a user removal, not an init failure, so it is
// never counted.
func recordInitOutcome(ctx context.Context, o initOutcome) {
	if o == initOutcomeNone || errors.Is(ctx.Err(), context.Canceled) {
		return
	}
	events.DownloadInitFailed(o == initOutcomeFailed)
}
