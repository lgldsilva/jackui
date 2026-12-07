package publicationdrive

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lgldsilva/jackui/internal/publicationfence"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// ErrState reports an unusable, inconsistent or misbound Drive upload journal:
// unknown file, ambiguous reverse lookup, stale fence, expired lease, intent
// not publishing, or account/destination/folder diverging from the persisted
// binding.
var ErrState = errors.New("google Drive upload state unavailable")

// UploadState is one intent's provider session. FileID, FolderID and DriveID
// bind the pre-generated file to the physical folder resolved when the session
// was opened; RevisionID is the revision Drive reported for the bytes this
// journal created. SessionURL is a bearer secret kept encrypted at rest.
type UploadState struct {
	FileID     string
	FolderID   string
	DriveID    string
	RevisionID string
	SessionURL string
	// UnprovenHead is the head the file had before a lost-acknowledgement
	// recovery's update session: a completion naming it proves nothing
	// about this operation's bytes. Saves never erase it.
	UnprovenHead string
}

// MatchesDestination reports whether the session was opened for this physical
// destination.
func (s UploadState) MatchesDestination(d DriveDestination) bool {
	return s.FolderID != "" && s.FolderID == d.FolderID && s.DriveID == d.DriveID
}

// StateStore persists upload sessions. Load and Save are scoped by (account,
// logical destination, operation key); Save must validate the write against the
// owning intent (fence, lease, account, destination, state) and reject any
// change to the physical binding of an existing row.
type StateStore interface {
	Load(ctx context.Context, account, destination, key string) (UploadState, error)
	Save(ctx context.Context, account, destination, key string, state UploadState) error
	DestinationForFile(ctx context.Context, account, fileID string) (string, error)
}

// SQLStateStore persists pre-generated Drive ids together with the physical
// folder/drive they were created for and the revision created by the upload,
// and encrypts resumable session URLs. The caller must supply a stable 32-byte
// key from a secret manager; no fallback key is provided. The migration creates
// publication_drive_uploads.
type SQLStateStore struct {
	DB  *sql.DB
	key []byte
}

func NewSQLStateStore(db *sql.DB, encryptionKey []byte) (*SQLStateStore, error) {
	if db == nil || len(encryptionKey) != 32 {
		return nil, ErrState
	}
	return &SQLStateStore{DB: db, key: append([]byte(nil), encryptionKey...)}, nil
}

func (s *SQLStateStore) Load(ctx context.Context, account, destination, key string) (UploadState, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || destination == "" || key == "" {
		return UploadState{}, ErrState
	}
	var state UploadState
	var encrypted sql.NullString
	err := s.DB.QueryRowContext(ctx, `SELECT drive_file_id, drive_folder_id, drive_id, revision_id, unproven_head_id, resumable_session_ciphertext FROM publication_drive_uploads WHERE account_id=$1 AND destination_id=$2 AND idempotency_key=$3`, account, destination, key).Scan(&state.FileID, &state.FolderID, &state.DriveID, &state.RevisionID, &state.UnprovenHead, &encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return UploadState{}, err
	}
	if state.FolderID == "" {
		return UploadState{}, ErrState
	}
	if encrypted.Valid {
		// The ciphertext carries the physical folder as associated data, so a
		// session persisted for another folder cannot be reused under this one.
		state.SessionURL, err = s.decrypt(account, destination, key, state.FolderID, encrypted.String)
		if err != nil {
			return UploadState{}, err
		}
	}
	return state, nil
}

// DestinationForFile resolves a Drive file id to its single logical destination.
// The (account_id, drive_file_id) index is unique (migration 0014); zero or more
// than one row is an inconsistent journal and fails closed.
func (s *SQLStateStore) DestinationForFile(ctx context.Context, account, fileID string) (string, error) {
	if s == nil || s.DB == nil || ctx == nil || account == "" || fileID == "" {
		return "", ErrState
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT destination_id FROM publication_drive_uploads WHERE account_id=$1 AND drive_file_id=$2`, account, fileID)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var destinations []string
	for rows.Next() {
		var destination string
		if err := rows.Scan(&destination); err != nil {
			return "", err
		}
		destinations = append(destinations, destination)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if len(destinations) != 1 {
		return "", ErrState
	}
	return destinations[0], nil
}

// Save writes one intent's provider session under the caller's fencing token.
// The journal row is bound to the intent it serves: the fencing token must be
// current and the lease unexpired (clock_timestamp: measured after the row lock
// is acquired, not when the statement started waiting), and the intent must be
// publishing under the same provider account and logical destination as this
// write. Any divergence is rejected before any network side effect: a stale
// fence or an expired lease as ErrState wrapping publicationintent.ErrLeaseLost,
// a misbound row as ErrState alone.
func (s *SQLStateStore) Save(ctx context.Context, account, destination, key string, state UploadState) error {
	if s == nil || s.DB == nil || ctx == nil || account == "" || destination == "" || key == "" || state.FileID == "" || state.FolderID == "" {
		return ErrState
	}
	fence := publicationfence.Token(ctx)
	intentID := strings.TrimPrefix(key, "publication-intent:")
	if fence <= 0 || intentID == key || intentID == "" {
		return ErrState
	}
	ciphertext, err := s.sessionCiphertext(account, destination, key, state)
	if err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := lockBoundIntent(ctx, tx, intentID, fence, account, destination); err != nil {
		return err
	}
	// This row pins the revision the intent is later verified against, so it
	// is written under the 0019 node fence too: a no-op touch of the leased
	// intent row (revision untouched, the lease keeper's CAS relies on it)
	// fires the fence trigger and holds the node row share-locked until commit.
	if _, err := tx.ExecContext(ctx, `UPDATE publication_intents SET updated_at=updated_at WHERE id=$1`, intentID); err != nil {
		return publicationintent.NodeFenced(err)
	}
	// An existing row keeps its physical binding (file/folder/drive) and the
	// first revision recorded for it; a write that tries to change them affects
	// zero rows and fails closed. The unique (account_id, drive_file_id) index
	// rejects the same file id under another destination/key.
	result, err := tx.ExecContext(ctx, `INSERT INTO publication_drive_uploads(account_id,destination_id,idempotency_key,drive_file_id,drive_folder_id,drive_id,revision_id,fencing_token,resumable_session_ciphertext,unproven_head_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT(account_id,destination_id,idempotency_key) DO UPDATE SET fencing_token=EXCLUDED.fencing_token,
	 revision_id=COALESCE(NULLIF(EXCLUDED.revision_id,''),publication_drive_uploads.revision_id),
	 unproven_head_id=COALESCE(NULLIF(EXCLUDED.unproven_head_id,''),publication_drive_uploads.unproven_head_id),
	 resumable_session_ciphertext=COALESCE(EXCLUDED.resumable_session_ciphertext,publication_drive_uploads.resumable_session_ciphertext),
	 updated_at=now()
	 WHERE publication_drive_uploads.drive_file_id=EXCLUDED.drive_file_id AND publication_drive_uploads.drive_folder_id=EXCLUDED.drive_folder_id AND publication_drive_uploads.drive_id=EXCLUDED.drive_id AND publication_drive_uploads.fencing_token<=EXCLUDED.fencing_token AND (publication_drive_uploads.revision_id='' OR EXCLUDED.revision_id='' OR publication_drive_uploads.revision_id=EXCLUDED.revision_id)`, account, destination, key, state.FileID, state.FolderID, state.DriveID, state.RevisionID, fence, ciphertext, state.UnprovenHead)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrState
	}
	return tx.Commit()
}

// sessionCiphertext encrypts the resumable session URL for the journal; an
// empty URL is stored as NULL (nil), which keeps the persisted one on update.
func (s *SQLStateStore) sessionCiphertext(account, destination, key string, state UploadState) (any, error) {
	if state.SessionURL == "" {
		return nil, nil
	}
	value, err := s.encrypt(account, destination, key, state.FolderID, state.SessionURL)
	if err != nil {
		return nil, err
	}
	return value, nil
}

// lockBoundIntent row-locks the intent and checks that the caller still holds
// its lease under the same fencing token and that the intent is publishing
// under the same account and logical destination as the journal write.
func lockBoundIntent(ctx context.Context, tx *sql.Tx, intentID string, fence int64, account, destination string) error {
	var currentFence int64
	var active bool
	var intentAccount, intentDestination, intentState string
	if err := tx.QueryRowContext(ctx, `SELECT fencing_token,lease_expires_at>clock_timestamp(),target_account_id,destination_id,state FROM publication_intents WHERE id=$1 FOR UPDATE`, intentID).Scan(&currentFence, &active, &intentAccount, &intentDestination, &intentState); err != nil {
		return ErrState
	}
	if currentFence != fence || !active {
		// The caller's intent lease is stale or expired: keep the lost-lease
		// class so the worker skips the intent (another worker may hold it)
		// instead of backing off on an opaque state error.
		return fmt.Errorf("%w: %w", ErrState, publicationintent.ErrLeaseLost)
	}
	if intentAccount != account || intentDestination != destination || intentState != "publishing" {
		return ErrState
	}
	return nil
}

func (s *SQLStateStore) crypt() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
func (s *SQLStateStore) aad(account, destination, key, folder string) []byte {
	return []byte(account + "\x00" + destination + "\x00" + key + "\x00" + folder)
}
func (s *SQLStateStore) encrypt(account, destination, key, folder, value string) (string, error) {
	aead, err := s.crypt()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(value), s.aad(account, destination, key, folder))
	return base64.RawStdEncoding.EncodeToString(sealed), nil
}
func (s *SQLStateStore) decrypt(account, destination, key, folder, encoded string) (string, error) {
	aead, err := s.crypt()
	if err != nil {
		return "", err
	}
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil || len(raw) < aead.NonceSize() {
		return "", ErrState
	}
	nonce, ciphertext := raw[:aead.NonceSize()], raw[aead.NonceSize():]
	value, err := aead.Open(nil, nonce, ciphertext, s.aad(account, destination, key, folder))
	if err != nil {
		return "", ErrState
	}
	return string(value), nil
}
