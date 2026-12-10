package publicationdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// maxPackDepth bounds a pack folder chain (torrent name + directories):
// deeper layouts are refused rather than walked.
const maxPackDepth = 32

// PackFolder is one journaled Drive folder of a pack layout (#356): Path is
// its folder path under the destination, ParentID the folder it must stay
// in (the destination folder for a top-level path).
type PackFolder struct {
	Path     string
	FolderID string
	ParentID string
}

// PackFolderStore journals the Drive folders multi-file packs publish into.
// It is optional: a StateStore without it publishes only into the
// destination folder itself (an intent with a RemoteDir is then refused).
type PackFolderStore interface {
	// PackFolder returns the folder journaled for path (ok=false: none yet).
	PackFolder(ctx context.Context, account, destination, path string) (PackFolder, bool, error)
	// PackFolderByID returns the journaled folder with id folderID.
	PackFolderByID(ctx context.Context, account, destination, folderID string) (PackFolder, bool, error)
	// SavePackFolder journals f unless its path already has a folder, and
	// returns the folder the journal holds for the path (the first writer
	// wins a race).
	SavePackFolder(ctx context.Context, account, destination string, f PackFolder) (PackFolder, error)
	// FileFolder returns the physical folder a published file was journaled
	// under (publication_drive_uploads.drive_folder_id).
	FileFolder(ctx context.Context, account, fileID string) (string, error)
}

func (p *Provider) packFolders() (PackFolderStore, bool) {
	store, ok := p.State.(PackFolderStore)
	return store, ok
}

// isPackState reports a journaled session opened under a pack folder of the
// destination (its folder differs from the destination folder but the drive
// matches); bindPhysical then proves the folder chain.
func (p *Provider) isPackState(state UploadState, root DriveDestination) bool {
	_, ok := p.packFolders()
	return ok && state.FolderID != "" && state.FolderID != root.FolderID && state.DriveID == root.DriveID
}

// bindPhysical returns the physical folder an upload operates in: the
// destination folder, or the pack folder the session was journaled under
// (its chain re-proven live), or — for a new session with a RemoteDir in
// ctx and create set — the pack folder chain, created as needed.
func (p *Provider) bindPhysical(ctx context.Context, c *http.Client, base, account, destination string, root DriveDestination, state UploadState, create bool) (DriveDestination, error) {
	dir := publicationintent.RemoteDirFrom(ctx)
	if state.FileID != "" {
		if state.FolderID == root.FolderID {
			if dir != "" {
				return DriveDestination{}, ErrDestinationChanged
			}
			return root, nil
		}
		physical, folderPath, err := p.verifyPackFolder(ctx, c, base, account, destination, root, state.FolderID)
		if err != nil {
			return DriveDestination{}, err
		}
		if dir != "" && folderPath != dir {
			return DriveDestination{}, ErrDestinationChanged
		}
		return physical, nil
	}
	if dir == "" || !create {
		return root, nil
	}
	return p.ensurePackFolder(ctx, c, base, account, destination, root, dir)
}

// ensurePackFolder makes every folder of dir exist under the destination,
// in order, and returns the innermost one as the physical destination. Each
// folder id is pre-generated and journaled before the create, so a retry (or
// a concurrent upload of another file of the same pack) converges on the same
// folder; an existing folder is accepted only where the journal says it is.
func (p *Provider) ensurePackFolder(ctx context.Context, c *http.Client, base, account, destination string, root DriveDestination, dir string) (DriveDestination, error) {
	store, ok := p.packFolders()
	parts := strings.Split(dir, "/")
	if !ok || !publicationintent.ValidRemoteDir(dir) || len(parts) > maxPackDepth {
		return DriveDestination{}, ErrUnsupported
	}
	parent := root.FolderID
	for i, name := range parts {
		folderPath := strings.Join(parts[:i+1], "/")
		f, found, err := store.PackFolder(ctx, account, destination, folderPath)
		if err != nil {
			return DriveDestination{}, err
		}
		if !found {
			if f, err = p.journalPackFolder(ctx, c, base, store, account, destination, PackFolder{Path: folderPath, ParentID: parent}); err != nil {
				return DriveDestination{}, err
			}
		}
		if f.ParentID != parent {
			return DriveDestination{}, ErrDestinationChanged
		}
		if err := p.ensureFolderLive(ctx, c, base, account, f, name, root.DriveID); err != nil {
			return DriveDestination{}, err
		}
		parent = f.FolderID
	}
	return DriveDestination{FolderID: parent, DriveID: root.DriveID}, nil
}

// journalPackFolder pre-generates the folder's id and journals it (durable
// before the create), returning the journal's winner for the path.
func (p *Provider) journalPackFolder(ctx context.Context, c *http.Client, base string, store PackFolderStore, account, destination string, f PackFolder) (PackFolder, error) {
	id, err := p.generateID(ctx, c, base)
	if err != nil {
		return PackFolder{}, err
	}
	f.FolderID = id
	if err := p.authorizeEffect(ctx); err != nil {
		return PackFolder{}, err
	}
	return store.SavePackFolder(ctx, account, destination, f)
}

// ensureFolderLive accepts the journaled folder when it exists where the
// journal says, and creates it (with its journaled id) when Drive does not
// know the id yet. Drive's 409 for an id that exists means a concurrent or
// earlier create won: the folder is then re-read and checked.
func (p *Provider) ensureFolderLive(ctx context.Context, c *http.Client, base, account string, f PackFolder, name, driveID string) error {
	m, err := p.getFile(ctx, c, base, account, f.FolderID)
	if err == nil {
		return packFolderAt(m, f.ParentID, driveID)
	}
	if !isHTTP(err, http.StatusNotFound) {
		return err
	}
	if err := p.authorizeEffect(ctx); err != nil {
		return err
	}
	err = p.createFolder(ctx, c, base, f.FolderID, name, f.ParentID)
	if isHTTP(err, http.StatusConflict) {
		if m, err = p.getFile(ctx, c, base, account, f.FolderID); err != nil {
			return err
		}
		return packFolderAt(m, f.ParentID, driveID)
	}
	return err
}

func (p *Provider) createFolder(ctx context.Context, c *http.Client, base, id, name, parent string) error {
	metadata, _ := json.Marshal(map[string]any{"id": id, "name": name, "parents": []string{parent}, "mimeType": folderMimeType})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/files?fields=id&supportsAllDrives=true", bytes.NewReader(metadata))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := p.do(ctx, c, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return httpStatus(resp)
	}
	var m struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil || m.ID != id {
		return errors.New("drive folder create response identity mismatch")
	}
	return nil
}

// verifyPackFolder proves, read-only, that folderID is a journaled pack
// folder of the destination whose whole chain still sits where the journal
// says (each folder live, untrashed, in its journaled parent, on the
// destination's drive) up to the destination folder. It returns the folder
// as the physical destination and its journaled path.
func (p *Provider) verifyPackFolder(ctx context.Context, c *http.Client, base, account, destination string, root DriveDestination, folderID string) (DriveDestination, string, error) {
	store, ok := p.packFolders()
	if !ok {
		return DriveDestination{}, "", ErrDestinationChanged
	}
	leaf, child := "", ""
	id := folderID
	for depth := 0; depth < maxPackDepth; depth++ {
		f, found, err := store.PackFolderByID(ctx, account, destination, id)
		if err != nil {
			return DriveDestination{}, "", err
		}
		if !found || !chainStep(f, child) {
			return DriveDestination{}, "", ErrDestinationChanged
		}
		if depth == 0 {
			leaf = f.Path
		}
		m, err := p.getFile(ctx, c, base, account, f.FolderID)
		if err != nil {
			return DriveDestination{}, "", err
		}
		if err := packFolderAt(m, f.ParentID, root.DriveID); err != nil {
			return DriveDestination{}, "", err
		}
		if f.ParentID == root.FolderID {
			if strings.Contains(f.Path, "/") {
				return DriveDestination{}, "", ErrDestinationChanged
			}
			return DriveDestination{FolderID: folderID, DriveID: root.DriveID}, leaf, nil
		}
		child, id = f.Path, f.ParentID
	}
	return DriveDestination{}, "", ErrDestinationChanged
}

// chainStep checks that f is the parent path of child (or the leaf itself,
// child ""): the journaled ids and paths must describe the same chain.
func chainStep(f PackFolder, child string) bool {
	if !publicationintent.ValidRemoteDir(f.Path) || f.Path == "" {
		return false
	}
	return child == "" || path.Dir(child) == f.Path
}

// packFolderAt requires a live folder inside parent on the expected drive.
func packFolderAt(m fileMeta, parent, driveID string) error {
	if m.MimeType != folderMimeType || m.Trashed || !containsString(m.Parents, parent) || (driveID != "" && m.DriveID != driveID) {
		return errors.New("drive pack folder is outside its journaled parent")
	}
	return nil
}
