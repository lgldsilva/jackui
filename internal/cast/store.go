package cast

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNoDevice  = errors.New("no such TV")
	ErrDuplicate = errors.New("a TV with this address is already registered")
	ErrNoUser    = errors.New("no such user")
	ErrChanged   = errors.New("the registration of this TV changed meanwhile")
)

// Device is a registered renderer. Host is unique and UDN is not: two boxes
// of the same model were seen announcing what looks like a factory UDN.
type Device struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Host     string `json:"host"`
	UDN      string `json:"udn"`
	Users    []int  `json:"users"` // who may use it, besides administrators
	// Version changes with everything here but the port, which the server may
	// find by itself. An editor sends back the one it read.
	Version string `json:"version"`
}

// version sums up what an edit is based on.
func (d Device) version() string {
	raw, _ := json.Marshal([]any{d.Name, d.Host, d.UDN, d.Users}) // plain values never fail
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

// Store keeps the registered TVs and who may use them.
type Store struct{ db *sql.DB }

// NewStore wraps the shared pool.
func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func scanDevice(row interface{ Scan(...any) error }) (Device, error) {
	d := Device{Users: []int{}}
	err := row.Scan(&d.ID, &d.Name, &d.Location, &d.Host, &d.UDN)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNoDevice
	}
	return d, err
}

// List returns every TV with its users.
func (s *Store) List(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, location, host, udn FROM cast_devices ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	list := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	users, err := s.grants(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if u := users[list[i].ID]; u != nil {
			list[i].Users = u
		}
		list[i].Version = list[i].version()
	}
	return list, nil
}

func (s *Store) grants(ctx context.Context) (map[int64][]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, user_id FROM cast_device_grants ORDER BY user_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64][]int{}
	for rows.Next() {
		var id int64
		var uid int
		if err := rows.Scan(&id, &uid); err != nil {
			return nil, err
		}
		out[id] = append(out[id], uid)
	}
	return out, rows.Err()
}

// Get returns one TV, without its users.
func (s *Store) Get(ctx context.Context, id int64) (Device, error) {
	return scanDevice(s.db.QueryRowContext(ctx, `SELECT id, name, location, host, udn FROM cast_devices WHERE id = $1`, id))
}

// GetWithUsers returns one TV and its users as they were at one moment, for
// Update to tell what changed since. Hence a single statement.
func (s *Store) GetWithUsers(ctx context.Context, id int64) (Device, error) {
	d := Device{Users: []int{}}
	rows, err := s.db.QueryContext(ctx, `SELECT d.id, d.name, d.location, d.host, d.udn, g.user_id
		FROM cast_devices d LEFT JOIN cast_device_grants g ON g.device_id = d.id WHERE d.id = $1 ORDER BY g.user_id`, id)
	if err != nil {
		return d, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var uid sql.NullInt64
		if err := rows.Scan(&d.ID, &d.Name, &d.Location, &d.Host, &d.UDN, &uid); err != nil {
			return d, err
		}
		if uid.Valid {
			d.Users = append(d.Users, int(uid.Int64))
		}
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	if d.ID == 0 {
		return d, ErrNoDevice
	}
	d.Version = d.version()
	return d, nil
}

// Granted reports whether the TV exists and the user may use it.
func (s *Store) Granted(ctx context.Context, id int64, userID int, admin bool) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cast_devices d WHERE d.id = $1 AND ($3
		OR EXISTS(SELECT 1 FROM cast_device_grants g WHERE g.device_id = d.id AND g.user_id = $2)))`, id, userID, admin).Scan(&ok)
	return ok, err
}

// Create registers a TV and its users.
func (s *Store) Create(ctx context.Context, d Device) (Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return d, err
	}
	defer func() { _ = tx.Rollback() }()
	err = tx.QueryRowContext(ctx, `INSERT INTO cast_devices (name, location, host, udn) VALUES ($1,$2,$3,$4) RETURNING id`,
		d.Name, d.Location, d.Host, d.UDN).Scan(&d.ID)
	if err != nil {
		return d, saveError(err)
	}
	if err := setUsers(ctx, tx, &d); err != nil {
		return d, err
	}
	return d, tx.Commit()
}

// Update replaces a TV and its users, unless somebody else changed them since
// before was read (ErrChanged). The TV being found on another port meanwhile is
// not a conflict for whoever is not changing its address.
func (s *Store) Update(ctx context.Context, before, d Device) (Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return d, err
	}
	defer func() { _ = tx.Rollback() }()
	// The row lock also orders the edits of the users.
	now, err := scanDevice(tx.QueryRowContext(ctx, `SELECT id, name, location, host, udn FROM cast_devices WHERE id = $1 FOR UPDATE`, before.ID))
	if err != nil {
		return d, err
	}
	if now.Users, err = usersOf(ctx, tx, now.ID); err != nil {
		return d, err
	}
	d.ID = now.ID
	if d.Location, err = settleLocation(now, before, d); err != nil {
		return d, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE cast_devices SET name=$2, location=$3, host=$4, udn=$5 WHERE id=$1`,
		d.ID, d.Name, d.Location, d.Host, d.UDN); err != nil {
		return d, saveError(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cast_device_grants WHERE device_id = $1`, d.ID); err != nil {
		return d, err
	}
	if err := setUsers(ctx, tx, &d); err != nil {
		return d, err
	}
	return d, tx.Commit()
}

// settleLocation returns the address to save, or ErrChanged when what is
// registered now is not what d was made from.
func settleLocation(now, before, d Device) (string, error) {
	switch {
	case now.version() != before.version():
		return "", ErrChanged
	case now.Location == before.Location || now.Location == d.Location:
		return d.Location, nil
	case d.Location == before.Location && d.UDN == before.UDN:
		return now.Location, nil // Relocate came first
	}
	return "", ErrChanged
}

// setUsers writes the users of a TV that has none, and completes d.
func setUsers(ctx context.Context, tx *sql.Tx, d *Device) error {
	users := append([]int{}, d.Users...)
	slices.Sort(users)
	d.Users = slices.Compact(users)
	d.Version = d.version()
	for _, uid := range d.Users {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cast_device_grants (device_id, user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, d.ID, uid); err != nil {
			return saveError(err)
		}
	}
	return nil
}

func usersOf(ctx context.Context, tx *sql.Tx, id int64) ([]int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM cast_device_grants WHERE device_id = $1 ORDER BY user_id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	users := []int{}
	for rows.Next() {
		var uid int
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		users = append(users, uid)
	}
	return users, rows.Err()
}

// Relocate saves where a TV was found, unless its registration changed since d
// was read: an administrator's edit wins.
func (s *Store) Relocate(ctx context.Context, d Device, location string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE cast_devices SET location = $1 WHERE id = $2 AND location = $3 AND udn = $4`,
		location, d.ID, d.Location, d.UDN)
	return err
}

func saveError(err error) error {
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && pg.Code == "23505":
		return ErrDuplicate
	case errors.As(err, &pg) && pg.Code == "23503":
		return ErrNoUser
	}
	return err
}

// Delete forgets a TV.
func (s *Store) Delete(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM cast_devices WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(ErrNoDevice, err)
	}
	return nil
}
