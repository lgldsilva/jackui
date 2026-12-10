package publicationdrive

import (
	"context"
	"database/sql"
	"errors"
)

// PackFolder implements PackFolderStore (migration 0029).
func (s *SQLStateStore) PackFolder(ctx context.Context, account, destination, root, path string) (PackFolder, bool, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || destination == "" || root == "" || path == "" {
		return PackFolder{}, false, ErrState
	}
	return scanPackFolder(s.DB.QueryRowContext(ctx, `SELECT path, folder_id, parent_id, root_folder_id FROM publication_drive_folders
	 WHERE account_id=$1 AND destination_id=$2 AND root_folder_id=$3 AND path=$4`, account, destination, root, path))
}

// PackFolderByID implements PackFolderStore.
func (s *SQLStateStore) PackFolderByID(ctx context.Context, account, destination, folderID string) (PackFolder, bool, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || destination == "" || folderID == "" {
		return PackFolder{}, false, ErrState
	}
	return scanPackFolder(s.DB.QueryRowContext(ctx, `SELECT path, folder_id, parent_id, root_folder_id FROM publication_drive_folders
	 WHERE account_id=$1 AND destination_id=$2 AND folder_id=$3`, account, destination, folderID))
}

// SavePackFolder implements PackFolderStore: the first journaled folder of a
// path wins, and every caller gets that one back.
func (s *SQLStateStore) SavePackFolder(ctx context.Context, account, destination string, f PackFolder) (PackFolder, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || destination == "" || !completeFolder(f) {
		return PackFolder{}, ErrState
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO publication_drive_folders (account_id, destination_id, root_folder_id, path, folder_id, parent_id)
	 VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (account_id, destination_id, root_folder_id, path) DO NOTHING`,
		account, destination, f.Root, f.Path, f.FolderID, f.ParentID); err != nil {
		return PackFolder{}, err
	}
	return s.journaled(ctx, account, destination, f)
}

// ReplacePackFolder implements PackFolderStore: a compare-and-set on the
// old folder id, so a concurrent replacement wins and is returned.
func (s *SQLStateStore) ReplacePackFolder(ctx context.Context, account, destination string, old, next PackFolder) (PackFolder, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || destination == "" || !completeFolder(next) ||
		old.FolderID == "" || old.Path != next.Path || old.Root != next.Root {
		return PackFolder{}, ErrState
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE publication_drive_folders SET folder_id=$5, parent_id=$6
	 WHERE account_id=$1 AND destination_id=$2 AND root_folder_id=$3 AND path=$4 AND folder_id=$7`,
		account, destination, next.Root, next.Path, next.FolderID, next.ParentID, old.FolderID); err != nil {
		return PackFolder{}, err
	}
	return s.journaled(ctx, account, destination, next)
}

func completeFolder(f PackFolder) bool {
	return f.Path != "" && f.FolderID != "" && f.ParentID != "" && f.Root != ""
}

// journaled re-reads the folder the journal holds for f's (root, path).
func (s *SQLStateStore) journaled(ctx context.Context, account, destination string, f PackFolder) (PackFolder, error) {
	got, ok, err := s.PackFolder(ctx, account, destination, f.Root, f.Path)
	if err != nil {
		return PackFolder{}, err
	}
	if !ok {
		return PackFolder{}, ErrState
	}
	return got, nil
}

// FileFolder implements PackFolderStore: the folder a file was journaled
// under; zero or several rows fail closed like DestinationForFile.
func (s *SQLStateStore) FileFolder(ctx context.Context, account, fileID string) (string, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || fileID == "" {
		return "", ErrState
	}
	var folder string
	err := s.DB.QueryRowContext(ctx, `SELECT drive_folder_id FROM publication_drive_uploads
	 WHERE account_id=$1 AND drive_file_id=$2`, account, fileID).Scan(&folder)
	if err != nil || folder == "" {
		return "", ErrState
	}
	return folder, nil
}

func scanPackFolder(row *sql.Row) (PackFolder, bool, error) {
	var f PackFolder
	err := row.Scan(&f.Path, &f.FolderID, &f.ParentID, &f.Root)
	if errors.Is(err, sql.ErrNoRows) {
		return PackFolder{}, false, nil
	}
	if err != nil {
		return PackFolder{}, false, err
	}
	return f, true, nil
}
