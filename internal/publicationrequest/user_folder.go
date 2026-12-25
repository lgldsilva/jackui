package publicationrequest

import (
	"context"
	"errors"
	"fmt"

	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// ErrUserFolder: the destination keeps each user's files in a folder named
// after them, and this user's name cannot be that folder.
var ErrUserFolder = errors.New("publicationrequest: the username cannot name a private folder")

// maxFolderName is the longest name a mount can show (NAME_MAX).
const maxFolderName = 255

// userFolder is the folder userID publishes into at a destination, "" when the
// destination is not split by user. It never falls back to the destination
// itself: a name that cannot be a folder is refused.
func (s *Service) userFolder(ctx context.Context, userID int64, account, logical string) (string, error) {
	if s.cfg.UserFolder == nil {
		return "", nil
	}
	folder, err := s.cfg.UserFolder(ctx, userID, account, logical)
	if err != nil {
		return "", folderRefused(err)
	}
	if folder != "" && (len(folder) > maxFolderName || folder != folderComponent(folder) || !ValidSubdir(folder)) {
		return "", ErrUserFolder
	}
	return folder, nil
}

// under places a sub-folder inside the user's folder.
func under(folder, subdir string) string {
	if folder == "" || subdir == "" {
		return folder + subdir
	}
	return folder + "/" + subdir
}

// folderRefused names the database's refusal of a private folder.
func folderRefused(err error) error {
	if errors.Is(err, publicationintent.ErrPrivateFolder) {
		return fmt.Errorf("%w: %w", ErrUserFolder, err)
	}
	return err
}
