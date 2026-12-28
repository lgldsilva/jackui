// Package push persists Web Push subscriptions + the in-app notification feed
// and delivers notifications to both. The VAPID key pair is generated once and
// stored alongside the subscriptions, so reinstalling the container keeps the
// browser subscriptions valid as long as the state dir survives.
package push

import (
	"context"
	"database/sql"
	"errors"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/lgldsilva/jackui/internal/dbutil"
)

// Subscription is one browser push endpoint owned by a user.
type Subscription struct {
	UserID   int
	Endpoint string
	P256dh   string
	Auth     string
}

// Notification is one entry of the in-app feed (the bell).
type Notification struct {
	ID        int       `json:"id"`
	UserID    int       `json:"userId"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Magnet    string    `json:"magnet,omitempty"`
	Read      bool      `json:"read"`
	CreatedAt time.Time `json:"createdAt"`
}

type Store struct {
	db *dbutil.DB
}

// New wires the push store onto the shared Postgres pool. Schema is applied
// centrally (internal/db migrations).
func New(pool *sql.DB) (*Store, error) {
	return &Store{db: dbutil.Wrap(pool)}, nil
}

// Close is a no-op: the shared pool's lifecycle is owned by main.

// LoadOrCreateVAPID returns the persisted VAPID pair, generating it on first
// boot. Rotating the pair would invalidate every browser subscription, so it
// is generated exactly once.
func (s *Store) LoadOrCreateVAPID(ctx context.Context) (publicKey, privateKey string, err error) {
	row := s.db.QueryRowContext(ctx, `SELECT public_key, private_key FROM vapid_keys WHERE id=1`)
	switch err = row.Scan(&publicKey, &privateKey); {
	case err == nil:
		return publicKey, privateKey, nil
	case errors.Is(err, sql.ErrNoRows):
		privateKey, publicKey, err = webpush.GenerateVAPIDKeys()
		if err != nil {
			return "", "", err
		}
		// ON CONFLICT + re-read: two nodes booting on an empty shared DB both
		// generate a pair; the loser must adopt the winner's, not error out.
		if _, err = s.db.ExecContext(ctx, `INSERT INTO vapid_keys(id, public_key, private_key) VALUES(1, ?, ?) ON CONFLICT (id) DO NOTHING`, publicKey, privateKey); err != nil {
			return "", "", err
		}
		err = s.db.QueryRowContext(ctx, `SELECT public_key, private_key FROM vapid_keys WHERE id=1`).Scan(&publicKey, &privateKey)
		return publicKey, privateKey, err
	default:
		return "", "", err
	}
}

// ErrEndpointTaken means the endpoint belongs to another user and the caller
// did not present the keys of that very browser subscription.
var ErrEndpointTaken = errors.New("push endpoint belongs to another user")

// Subscribe upserts a browser endpoint for the user. An endpoint that changes
// hands (browser profile re-login as another user) is re-owned, not duplicated —
// but only for a caller presenting the subscription's own keys, which never
// leave the browser except through this API: knowing the endpoint URL alone
// must not take over somebody else's notifications.
func (s *Store) Subscribe(ctx context.Context, userID int, endpoint, p256dh, auth string) error {
	if endpoint == "" || p256dh == "" || auth == "" {
		return errors.New("endpoint, p256dh and auth are required")
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO push_subscriptions(user_id, endpoint, p256dh, auth) VALUES(?, ?, ?, ?)
		ON CONFLICT(endpoint) DO UPDATE SET user_id=excluded.user_id, p256dh=excluded.p256dh, auth=excluded.auth
		WHERE push_subscriptions.user_id=excluded.user_id
		   OR (push_subscriptions.p256dh=excluded.p256dh AND push_subscriptions.auth=excluded.auth)
	`, userID, endpoint, p256dh, auth)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrEndpointTaken, err)
	}
	return nil
}

// Release removes a browser subscription on proof of possession (endpoint plus
// its keys), whoever owns it: a browser signing out may no longer hold a valid
// session. Unknown or mismatched subscriptions are a silent no-op.
func (s *Store) Release(ctx context.Context, endpoint, p256dh, auth string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint=? AND p256dh=? AND auth=?`, endpoint, p256dh, auth)
	return err
}

// Owns reports whether the endpoint is registered to the user right now.
func (s *Store) Owns(ctx context.Context, userID int, endpoint string) (bool, error) {
	var owns bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM push_subscriptions WHERE user_id=? AND endpoint=?)`, userID, endpoint).Scan(&owns)
	return owns, err
}

// OwnsID is Owns by the hex SHA-256 of the endpoint, so a GET can ask about a
// subscription without putting its capability URL in access logs.
func (s *Store) OwnsID(ctx context.Context, userID int, id string) (bool, error) {
	var owns bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM push_subscriptions
		WHERE user_id=? AND encode(sha256(convert_to(endpoint, 'UTF8')), 'hex')=?)`, userID, id).Scan(&owns)
	return owns, err
}

// Unsubscribe removes the endpoint when owned by the user.
func (s *Store) Unsubscribe(ctx context.Context, userID int, endpoint string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE user_id=? AND endpoint=?`, userID, endpoint)
	return err
}

// DeleteEndpoint drops an endpoint regardless of owner — used when the push
// service reports it gone (404/410).
func (s *Store) DeleteEndpoint(ctx context.Context, endpoint string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE endpoint=?`, endpoint)
	return err
}

// SubscriptionsFor lists the user's registered endpoints.
func (s *Store) SubscriptionsFor(ctx context.Context, userID int) ([]Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user_id, endpoint, p256dh, auth FROM push_subscriptions WHERE user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Subscription{}
	for rows.Next() {
		sub := Subscription{}
		if err := rows.Scan(&sub.UserID, &sub.Endpoint, &sub.P256dh, &sub.Auth); err != nil {
			continue
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

const maxFeedPerUser = 200

// AddNotification appends to the in-app feed, trimming the oldest entries past
// maxFeedPerUser so the table can't grow unbounded.
func (s *Store) AddNotification(ctx context.Context, userID int, title, body, magnet string) error {
	return addNotification(ctx, s.db, userID, title, body, magnet)
}
func AddNotificationTx(ctx context.Context, tx *sql.Tx, userID int, title, body string) error {
	return addNotification(ctx, &dbutil.Tx{Tx: tx}, userID, title, body, "")
}

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func addNotification(ctx context.Context, db executor, userID int, title, body, magnet string) error {
	if _, err := db.ExecContext(ctx, `INSERT INTO notifications(user_id, title, body, magnet) VALUES(?, ?, ?, ?)`,
		userID, title, body, magnet); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `
		DELETE FROM notifications WHERE user_id=? AND id NOT IN (
			SELECT id FROM notifications WHERE user_id=? ORDER BY id DESC LIMIT ?
		)`, userID, userID, maxFeedPerUser)
	return err
}

// Notifications returns the newest entries of the user's feed.
func (s *Store) Notifications(ctx context.Context, userID, limit int) ([]Notification, error) {
	if limit <= 0 || limit > maxFeedPerUser {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, user_id, title, body, magnet, read, created_at
		FROM notifications WHERE user_id=? ORDER BY id DESC LIMIT ?`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Notification{}
	for rows.Next() {
		n := Notification{}
		var read int
		if err := rows.Scan(&n.ID, &n.UserID, &n.Title, &n.Body, &n.Magnet, &read, &n.CreatedAt); err != nil {
			continue
		}
		n.Read = read != 0
		out = append(out, n)
	}
	return out, rows.Err()
}

// NotifiedSince returns the title and body of each notification of the user's
// feed created after since whose title starts with prefix.
func (s *Store) NotifiedSince(ctx context.Context, userID int, prefix string, since time.Time) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT title || E'\n' || body FROM notifications WHERE user_id=? AND starts_with(title, ?) AND created_at > ?`,
		userID, prefix, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, rows.Err()
}

// UnreadCount returns how many feed entries the user hasn't read.
func (s *Store) UnreadCount(ctx context.Context, userID int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM notifications WHERE user_id=? AND read=0`, userID).Scan(&n)
	return n, err
}

// MarkAllRead flags the whole feed as read.
func (s *Store) MarkAllRead(ctx context.Context, userID int) error {
	_, err := s.db.ExecContext(ctx, `UPDATE notifications SET read=1 WHERE user_id=? AND read=0`, userID)
	return err
}
