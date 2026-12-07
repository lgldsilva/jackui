package publicationdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
)

// keepRevisionForever sets keepForever on the revision (re-authorizing the
// effect first) and requires Drive to confirm the same revision, retained,
// with the same size.
func (p *Provider) keepRevisionForever(ctx context.Context, c *http.Client, base, fileID string, revision revisionMeta) error {
	if err := p.authorizeEffect(ctx); err != nil {
		return err
	}
	patchURL := base + "/files/" + url.PathEscape(fileID) + "/revisions/" + url.PathEscape(revision.ID) + "?fields=id%2CkeepForever%2Csize&supportsAllDrives=true"
	patch, err := http.NewRequestWithContext(ctx, http.MethodPatch, patchURL, bytes.NewBufferString(`{"keepForever":true}`))
	if err != nil {
		return err
	}
	patch.Header.Set("Authorization", "Bearer "+p.Token)
	patch.Header.Set("Content-Type", "application/json")
	patched, err := p.do(ctx, c, patch)
	if err != nil {
		return err
	}
	var result revisionMeta
	decodeErr := json.NewDecoder(io.LimitReader(patched.Body, 64<<10)).Decode(&result)
	closeErr := patched.Body.Close()
	if decodeErr != nil {
		return decodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if patched.StatusCode != http.StatusOK {
		return httpStatus(patched)
	}
	if result.ID != revision.ID || !result.Keep || result.Size != revision.Size {
		return errors.New("drive did not confirm immutable revision retention")
	}
	return nil
}

// confirmPinnedHead re-reads the file after pinning and proves the pinned
// revision is still its head, with the same size, inside the destination.
func (p *Provider) confirmPinnedHead(ctx context.Context, c *http.Client, base, account, fileID string, revision revisionMeta, destination DriveDestination) (string, error) {
	latest, err := p.getFile(ctx, c, base, account, fileID)
	if err != nil {
		return "", err
	}
	if err := inDestination(latest, destination); err != nil {
		return "", err
	}
	if latest.HeadRevisionID != revision.ID || latest.Size != revision.Size {
		return "", errors.New("drive head changed during revision pin")
	}
	return revision.ID, nil
}
