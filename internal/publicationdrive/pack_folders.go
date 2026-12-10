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

// errPackFolderGone: a journaled pack folder is trashed or no longer in its
// journaled parent. Readback fails closed on it; a NEW upload replaces the
// folder (ensurePackFolder).
var errPackFolderGone = errors.New("drive pack folder is trashed or outside its journaled parent")

// PackFolder is one journaled Drive folder of a pack layout (#356): Path is
// its folder path under the destination, ParentID the folder it must stay
// in (the destination folder for a top-level path), Root the destination
// folder the chain hangs from (a remapped destination starts a new chain).
type PackFolder struct {
	Path     string
	FolderID string
	ParentID string
	Root     string
}

// PackFolderStore journals the Drive folders multi-file packs publish into.
// It is optional: a StateStore without it publishes only into the
// destination folder itself (an intent with a RemoteDir is then refused).
type PackFolderStore interface {
	// PackFolder returns the folder journaled for path under root
	// (ok=false: none yet).
	PackFolder(ctx context.Context, account, destination, root, path string) (PackFolder, bool, error)
	// PackFolderByID returns the journaled folder with id folderID.
	PackFolderByID(ctx context.Context, account, destination, folderID string) (PackFolder, bool, error)
	// SavePackFolder journals f unless its (root, path) already has a
	// folder, and returns the folder the journal holds (the first writer
	// wins a race).
	SavePackFolder(ctx context.Context, account, destination string, f PackFolder) (PackFolder, error)
	// ReplacePackFolder swaps the journaled folder old for next (same root
	// and path) only while the journal still holds old, and returns the
	// folder the journal holds afterwards.
	ReplacePackFolder(ctx context.Context, account, destination string, old, next PackFolder) (PackFolder, error)
	// FileFolder returns the physical folder a published file was journaled
	// under (publication_drive_uploads.drive_folder_id).
	FileFolder(ctx context.Context, account, fileID string) (string, error)
}

// packOp is one pack-folder operation's resolved context.
type packOp struct {
	c                          *http.Client
	base, account, destination string
	root                       DriveDestination
	store                      PackFolderStore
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
	store, ok := p.packFolders()
	if !ok {
		return DriveDestination{}, ErrUnsupported
	}
	return p.ensurePackFolder(ctx, packOp{c: c, base: base, account: account, destination: destination, root: root, store: store}, dir)
}

// ensurePackFolder makes every folder of dir exist under the destination,
// in order, and returns the innermost one as the physical destination. Each
// folder id is pre-generated and journaled before the create, so a retry (or
// a concurrent upload of another file of the same pack) converges on the same
// folder; an existing folder is accepted only where the journal says it is.
func (p *Provider) ensurePackFolder(ctx context.Context, op packOp, dir string) (DriveDestination, error) {
	parts := strings.Split(dir, "/")
	if !publicationintent.ValidRemoteDir(dir) || len(parts) > maxPackDepth {
		return DriveDestination{}, ErrUnsupported
	}
	parent := op.root.FolderID
	for i, name := range parts {
		f, err := p.ensurePackLevel(ctx, op, strings.Join(parts[:i+1], "/"), name, parent)
		if err != nil {
			return DriveDestination{}, err
		}
		parent = f.FolderID
	}
	return DriveDestination{FolderID: parent, DriveID: op.root.DriveID}, nil
}

// ensurePackLevel returns the live folder of one path under parent. A
// journaled folder that is gone (trashed, moved) or hangs from another
// parent (its parent was replaced) is replaced once by a fresh one: only a
// NEW upload gets here, and files already inside the old folder fail their
// readback anyway.
func (p *Provider) ensurePackLevel(ctx context.Context, op packOp, folderPath, name, parent string) (PackFolder, error) {
	f, found, err := op.store.PackFolder(ctx, op.account, op.destination, op.root.FolderID, folderPath)
	if err != nil {
		return PackFolder{}, err
	}
	if !found {
		if f, err = p.journalPackFolder(ctx, op, PackFolder{Path: folderPath, ParentID: parent, Root: op.root.FolderID}); err != nil {
			return PackFolder{}, err
		}
	}
	if f.ParentID == parent {
		err = p.ensureFolderLive(ctx, op, f, name)
		if !errors.Is(err, errPackFolderGone) {
			return f, err
		}
	}
	if f, err = p.replacePackFolder(ctx, op, f, parent); err != nil {
		return PackFolder{}, err
	}
	if f.ParentID != parent {
		return PackFolder{}, ErrDestinationChanged
	}
	return f, p.ensureFolderLive(ctx, op, f, name)
}

// journalPackFolder pre-generates the folder's id and journals it (durable
// before the create), returning the journal's winner for the path.
func (p *Provider) journalPackFolder(ctx context.Context, op packOp, f PackFolder) (PackFolder, error) {
	id, err := p.generateID(ctx, op.c, op.base)
	if err != nil {
		return PackFolder{}, err
	}
	f.FolderID = id
	if err := p.authorizeEffect(ctx); err != nil {
		return PackFolder{}, err
	}
	return op.store.SavePackFolder(ctx, op.account, op.destination, f)
}

// replacePackFolder journals a fresh id for old's path under parent
// (compare-and-set: a concurrent replacement wins and is returned).
func (p *Provider) replacePackFolder(ctx context.Context, op packOp, old PackFolder, parent string) (PackFolder, error) {
	id, err := p.generateID(ctx, op.c, op.base)
	if err != nil {
		return PackFolder{}, err
	}
	if err := p.authorizeEffect(ctx); err != nil {
		return PackFolder{}, err
	}
	return op.store.ReplacePackFolder(ctx, op.account, op.destination, old, PackFolder{Path: old.Path, FolderID: id, ParentID: parent, Root: old.Root})
}

// ensureFolderLive accepts the journaled folder when it exists where the
// journal says, and creates it (with its journaled id) when Drive does not
// know the id yet. Drive's 409 for an id that exists means a concurrent or
// earlier create won: the folder is then re-read and checked.
func (p *Provider) ensureFolderLive(ctx context.Context, op packOp, f PackFolder, name string) error {
	err := p.checkFolderLive(ctx, op, f)
	if !isHTTP(err, http.StatusNotFound) {
		return err
	}
	if err := p.authorizeEffect(ctx); err != nil {
		return err
	}
	err = p.createFolder(ctx, op.c, op.base, f.FolderID, name, f.ParentID)
	if isHTTP(err, http.StatusConflict) {
		return p.checkFolderLive(ctx, op, f)
	}
	return err
}

// checkFolderLive reads the folder and requires it in its journaled parent.
func (p *Provider) checkFolderLive(ctx context.Context, op packOp, f PackFolder) error {
	m, err := p.getFile(ctx, op.c, op.base, op.account, f.FolderID)
	if errors.Is(err, errTrashedObject) {
		return errPackFolderGone
	}
	if err != nil {
		return err
	}
	return packFolderAt(m, f.ParentID, op.root.DriveID)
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
		f, err := p.proveChainStep(ctx, chainLink{c: c, base: base, account: account, destination: destination, driveID: root.DriveID, rootID: root.FolderID}, store, id, child)
		if err != nil {
			return DriveDestination{}, "", err
		}
		if depth == 0 {
			leaf = f.Path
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

// chainLink is what proving one folder of a chain needs.
type chainLink struct {
	c                          *http.Client
	base, account, destination string
	driveID, rootID            string
}

// proveChainStep loads the journaled folder id (it must be the parent path
// of child) and checks it live in its journaled parent.
func (p *Provider) proveChainStep(ctx context.Context, l chainLink, store PackFolderStore, id, child string) (PackFolder, error) {
	f, found, err := store.PackFolderByID(ctx, l.account, l.destination, id)
	if err != nil {
		return PackFolder{}, err
	}
	if !found || f.Root != l.rootID || !chainStep(f, child) {
		return PackFolder{}, ErrDestinationChanged
	}
	m, err := p.getFile(ctx, l.c, l.base, l.account, f.FolderID)
	if err != nil {
		return PackFolder{}, err
	}
	return f, packFolderAt(m, f.ParentID, l.driveID)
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
		return errPackFolderGone
	}
	return nil
}
