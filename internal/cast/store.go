package cast

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrNoDevice  = errors.New("no such TV")
	ErrDuplicate = errors.New("a TV with this address is already registered")
	ErrNoUser    = errors.New("no such user")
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

// Granted reports whether the TV exists and the user may use it.
func (s *Store) Granted(ctx context.Context, id int64, userID int, admin bool) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM cast_devices d WHERE d.id = $1 AND ($3
		OR EXISTS(SELECT 1 FROM cast_device_grants g WHERE g.device_id = d.id AND g.user_id = $2)))`, id, userID, admin).Scan(&ok)
	return ok, err
}

// Save creates (ID 0) or replaces a TV and its users in one transaction.
func (s *Store) Save(ctx context.Context, d Device) (Device, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return d, err
	}
	defer func() { _ = tx.Rollback() }()
	if d.ID == 0 {
		err = tx.QueryRowContext(ctx, `INSERT INTO cast_devices (name, location, host, udn) VALUES ($1,$2,$3,$4) RETURNING id`,
			d.Name, d.Location, d.Host, d.UDN).Scan(&d.ID)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE cast_devices SET name=$2, location=$3, host=$4, udn=$5 WHERE id=$1 RETURNING id`,
			d.ID, d.Name, d.Location, d.Host, d.UDN).Scan(&d.ID)
	}
	if err != nil {
		return d, saveError(err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM cast_device_grants WHERE device_id = $1`, d.ID); err != nil {
		return d, err
	}
	sort.Ints(d.Users)
	for _, uid := range d.Users {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cast_device_grants (device_id, user_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, d.ID, uid); err != nil {
			return d, saveError(err)
		}
	}
	return d, tx.Commit()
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
	case errors.Is(err, sql.ErrNoRows):
		return ErrNoDevice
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
