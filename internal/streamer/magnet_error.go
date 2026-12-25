package streamer

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/lgldsilva/jackui/internal/httpretry"
)

// MagnetError keeps the reason a magnet was refused without the magnet: the
// parser quotes it (whole, or the hash with whatever ran into it), and a
// tracker URL in there can carry a passkey.
func MagnetError(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return httpretry.RedactURL(err)
	}
	// The remaining wrappers quote the hash; their causes do not.
	if cause := errors.Unwrap(err); cause != nil {
		return fmt.Errorf("bad info hash: %w", cause)
	}
	return err
}
