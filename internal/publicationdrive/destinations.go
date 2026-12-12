package publicationdrive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

var (
	// ErrDestinationUnknown: no ENABLED mapping of this logical destination
	// for this account. Nothing was asked of Drive.
	ErrDestinationUnknown = fmt.Errorf("drive destination not configured or disabled: %w", ErrUnsupported)
	// ErrDestinationInvalid: the mapped folder is missing, trashed, not a
	// folder, or lives in another drive than the mapping names.
	ErrDestinationInvalid = fmt.Errorf("drive destination folder unusable: %w", ErrUnsupported)
)

const folderMimeType = "application/vnd.google-apps.folder"

// FolderChecker confirms, read-only, that a physical destination is a live
// folder of the account (Provider.CheckFolder in production).
type FolderChecker interface {
	CheckFolder(ctx context.Context, account string, d DriveDestination) error
}

// SQLDestinationGuard is the production DestinationGuard: it maps (account,
// logical destination) to a folder through publication_drive_destinations
// (migration 0024) and confirms the folder on Drive before returning it.
//
// The same resolution gates READS of already published objects (OpenVersion,
// verification): disabling a row, or losing write access to the folder, also
// stops their readback until it is restored. Fail closed, deliberately: a
// destination nobody vouches for any more is not read from either.
//
// What it does NOT do: manage the table (rows are an operator's), authorize
// the intent's owner for the destination (the Executor's Authorizer does), or
// keep the folder valid after it answered — the adapter re-checks the object's
// parents on every reconciliation (inDestination).
type SQLDestinationGuard struct {
	db      *sql.DB
	folders FolderChecker
}

var _ DestinationGuard = (*SQLDestinationGuard)(nil)

// NewSQLDestinationGuard requires both the database and the folder checker:
// without the check a mapping to a deleted or foreign folder would be used.
func NewSQLDestinationGuard(db *sql.DB, folders FolderChecker) (*SQLDestinationGuard, error) {
	if db == nil || folders == nil {
		return nil, fmt.Errorf("%w: destination guard needs a database and a folder checker", ErrUnsupported)
	}
	return &SQLDestinationGuard{db: db, folders: folders}, nil
}

// ResolveDriveDestination returns the enabled mapping after the folder check.
// An unknown or disabled mapping is ErrDestinationUnknown; a database or
// Drive failure is returned as is, never as ErrUnsupported. Neither is
// terminal today: the executor returns provider errors unchanged and the
// worker retries them with backoff, so a misconfigured destination shows up
// as repeated warnings, not as a failed intent. The account is matched
// exactly (no case folding): the row must spell it as the intents do.
func (g *SQLDestinationGuard) ResolveDriveDestination(ctx context.Context, account, logical string) (DriveDestination, error) {
	if g == nil || ctx == nil {
		return DriveDestination{}, ErrUnsupported
	}
	if account == "" || logical == "" {
		return DriveDestination{}, ErrDestinationUnknown
	}
	var d DriveDestination
	err := g.db.QueryRowContext(ctx, `SELECT folder_id, drive_id FROM publication_drive_destinations
	 WHERE account_id = $1 AND logical_id = $2 AND enabled`, account, logical).Scan(&d.FolderID, &d.DriveID)
	if errors.Is(err, sql.ErrNoRows) {
		return DriveDestination{}, ErrDestinationUnknown
	}
	if err != nil {
		return DriveDestination{}, fmt.Errorf("drive destination lookup failed: %w", err)
	}
	if err := g.folders.CheckFolder(ctx, account, d); err != nil {
		return DriveDestination{}, err
	}
	return d, nil
}

// CheckFolder confirms, with GETs only, that the token is the account's and
// that d.FolderID is a live (untrashed) folder the account may add files to,
// in exactly d.DriveID — or, when d.DriveID is "", in the account's OWN My
// Drive (ownedByMe: a folder of another user merely shared with the account
// is refused, so publications never land in someone else's folder; an owned
// folder may still be shared onward — ownership is not privacy). The folder
// id must be the real id: the "root" alias answers with another id and is
// refused. A refusal is
// ErrDestinationInvalid; a transport or non-404 HTTP failure (403 included)
// is returned as is.
func (p *Provider) CheckFolder(ctx context.Context, account string, d DriveDestination) error {
	if ctx == nil || account == "" {
		return ErrUnsupported
	}
	if d.FolderID == "" {
		return ErrDestinationInvalid
	}
	c, base, _, err := p.config()
	if err != nil {
		return err
	}
	if err := p.checkAccount(ctx, c, base, account); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/files/"+url.PathEscape(d.FolderID)+"?fields=id%2CmimeType%2Ctrashed%2CdriveId%2CownedByMe%2Ccapabilities%2FcanAddChildren&supportsAllDrives=true", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return ErrDestinationInvalid
	}
	if resp.StatusCode != http.StatusOK {
		return httpStatus(resp)
	}
	var m struct {
		ID       string `json:"id"`
		MimeType string `json:"mimeType"`
		Trashed  bool   `json:"trashed"`
		DriveID  string `json:"driveId"`
		// OwnedByMe is unset for shared-drive items; for a My Drive folder it
		// tells the account's own folder from one merely shared with it.
		OwnedByMe    bool `json:"ownedByMe"`
		Capabilities struct {
			CanAddChildren bool `json:"canAddChildren"`
		} `json:"capabilities"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&m); err != nil {
		return err
	}
	if m.ID != d.FolderID || m.MimeType != folderMimeType || m.Trashed || m.DriveID != d.DriveID ||
		(d.DriveID == "" && !m.OwnedByMe) || !m.Capabilities.CanAddChildren {
		return ErrDestinationInvalid
	}
	return nil
}

// Encrypted reports whether the destination is marked encrypted (migration
// 0036). An unknown destination is an error, never "plain".
func (g *SQLDestinationGuard) Encrypted(ctx context.Context, account, logical string) (bool, error) {
	if g == nil || ctx == nil {
		return false, ErrUnsupported
	}
	var enc bool
	err := g.db.QueryRowContext(ctx, `SELECT encrypted FROM publication_drive_destinations
	 WHERE account_id = $1 AND logical_id = $2`, account, logical).Scan(&enc)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrDestinationUnknown
	}
	if err != nil {
		return false, fmt.Errorf("drive destination lookup failed: %w", err)
	}
	return enc, nil
}
