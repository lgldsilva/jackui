package publicationdrive

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

func (p *Provider) Upload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	op, state, err := p.prepareUpload(ctx, account, destination, key, size, body)
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if err := p.ensureFileID(ctx, op, &state); err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if state.SessionURL == "" {
		conflict, openErr := p.openSession(ctx, op, &state)
		if conflict {
			return p.reconcile(ctx, op, state, body, nil)
		}
		if openErr != nil {
			return publicationintent.RemoteObject{}, openErr
		}
	}
	if !p.validSessionURL(state.SessionURL, op.uploadBase) {
		return publicationintent.RemoteObject{}, ErrUnsupported
	}
	remote, consumed, err := p.transfer(ctx, op.c, op.uploadBase, state.SessionURL, state.FileID, size, body)
	if probeSessionExpired(err) {
		// Only the status probe (sent before any body byte is read) may restart
		// internally; the body is still at byte zero.
		conflict, reopenErr := p.openSession(ctx, op, &state)
		if conflict {
			return p.reconcile(ctx, op, state, body, nil)
		}
		if reopenErr != nil {
			return publicationintent.RemoteObject{}, reopenErr
		}
		remote, consumed, err = p.transfer(ctx, op.c, op.uploadBase, state.SessionURL, state.FileID, size, body)
	}
	return p.settleUpload(ctx, op, state, body, transferResult{remote: remote, consumed: consumed, err: err})
}

// prepareUpload validates the call, resolves the physical destination and the
// persisted session (sessionState) and checks the authenticated account.
func (p *Provider) prepareUpload(ctx context.Context, account, destination, key string, size int64, body io.Reader) (uploadOp, UploadState, error) {
	client, base, uploadBase, err := p.config()
	if err != nil || ctx == nil || account == "" || destination == "" || key == "" || size < 0 || body == nil {
		return uploadOp{}, UploadState{}, ErrUnsupported
	}
	if !p.EnableWrites || p.DestinationGuard == nil {
		return uploadOp{}, UploadState{}, ErrUnsupported
	}
	physical, state, err := p.sessionState(ctx, account, destination, key)
	if err != nil {
		return uploadOp{}, UploadState{}, err
	}
	if err := p.checkAccount(ctx, client, base, account); err != nil {
		return uploadOp{}, UploadState{}, err
	}
	if physical, err = p.bindPhysical(ctx, client, base, account, destination, physical, state, true); err != nil {
		return uploadOp{}, UploadState{}, err
	}
	op := uploadOp{c: client, base: base, uploadBase: uploadBase, account: account, destination: destination, key: key, size: size, physical: physical}
	return op, state, nil
}

// ensureFileID pre-generates the file id of a new upload and makes it durable
// (with its physical binding) before the session is initiated.
func (p *Provider) ensureFileID(ctx context.Context, op uploadOp, state *UploadState) error {
	if state.FileID != "" {
		return nil
	}
	state.FolderID, state.DriveID = op.physical.FolderID, op.physical.DriveID
	var err error
	state.FileID, err = p.generateID(ctx, op.c, op.base)
	if err != nil {
		return err
	}
	return p.saveState(ctx, op.account, op.destination, op.key, *state) // durable before initiation
}

// openSession (re-)initiates the resumable session and journals its URL.
// conflict reports Drive's 409 for the pre-generated id: the caller
// reconciles with the state as it stands (session URL as initiate left it).
func (p *Provider) openSession(ctx context.Context, op uploadOp, state *UploadState) (conflict bool, err error) {
	state.SessionURL, err = p.reinitiate(ctx, op.c, op.uploadBase, state.FileID, op.physical.FolderID, op.key, op.size)
	if isHTTP(err, http.StatusConflict) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, p.saveState(ctx, op.account, op.destination, op.key, *state)
}

// probeSessionExpired reports a 404 from the status probe, sent before any
// body byte was read: the only expiry that may restart the session in place.
func probeSessionExpired(err error) bool {
	var expired *sessionExpiredError
	return errors.As(err, &expired) && !expired.consumed
}

// transferResult is what one transfer returned.
type transferResult struct {
	remote   fileMeta
	consumed bool
	err      error
}

// settleUpload turns a transfer's outcome into Upload's result.
func (p *Provider) settleUpload(ctx context.Context, op uploadOp, state UploadState, body io.Reader, res transferResult) (publicationintent.RemoteObject, error) {
	// Drive's documented 409 is a reconciliation only when THIS call read no
	// body (the probe, or a re-initiation after it). A 409 from the data PUT
	// (consumed) arrives after the body was sent: it is a conflict to surface,
	// never ErrCompletionReconciled, whose contract says the body was not read
	// and whose streaming handling skips Verify.
	if isHTTP(res.err, http.StatusConflict) && !res.consumed {
		return p.reconcile(ctx, op, state, body, nil)
	}
	// A 404 after body bytes were consumed is returned as sessionExpiredError
	// (RestartFromSource): the caller restarts from byte zero of its snapshot.
	if res.err != nil {
		return publicationintent.RemoteObject{}, res.err
	}
	remote := res.remote
	if remote.ID != state.FileID || remote.Size != op.size {
		return publicationintent.RemoteObject{}, errors.New("drive upload response identity or size mismatch")
	}
	if !res.consumed {
		return p.reconcile(ctx, op, state, body, &remote)
	}
	return p.finishUpload(ctx, op, state, remote)
}
