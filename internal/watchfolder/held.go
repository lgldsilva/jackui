package watchfolder

import (
	"context"

	"github.com/lgldsilva/jackui/internal/watchfolder/held"
)

// maxHeldList bounds one owner's held list (the Downloads page).
const maxHeldList = 200

// HeldItem is held.Item.
type HeldItem = held.Item

func (r LedgerRow) heldItem() HeldItem {
	return HeldItem{ID: r.ID, Name: r.FileName, Alias: r.Alias, Subdir: r.Subdir, Size: r.TotalSize, Files: r.FileCount,
		Hold: r.Hold, Seed: r.Seed, Starting: r.State == StateStart, CreatedAt: r.CreatedAt}
}

// Hold records token's drop as held: what it will publish and why it waits.
func (l *Ledger) Hold(ctx context.Context, token, magnet, hold string, seed bool) error {
	return one(l.db.ExecContext(ctx, `UPDATE watch_folder_items SET state='held', reason='', magnet=?, hold=?, seed=?, updated_at=now()
	 WHERE claim_token=? AND state='claimed'`, magnet, hold, seed, token))
}

// ListHeld returns the owner's held and starting items, oldest first.
func (l *Ledger) ListHeld(ctx context.Context, owner int) ([]LedgerRow, error) {
	return l.list(ctx, `SELECT `+ledgerCols+` FROM watch_folder_items WHERE owner_id=? AND state IN ('held', 'start') ORDER BY id LIMIT ?`,
		owner, maxHeldList)
}

// HeldItems is ListHeld as the Downloads page shows it.
func (l *Ledger) HeldItems(ctx context.Context, owner int) ([]HeldItem, error) {
	rows, err := l.ListHeld(ctx, owner)
	out := make([]HeldItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.heldItem())
	}
	return out, err
}

// Start hands the owner's held item to the scanner (any node may call it:
// the primary's scanner runs it). ErrHeldNotFound when it is not theirs or
// no longer held.
func (l *Ledger) Start(ctx context.Context, id int64, owner int) error {
	return l.moveHeld(ctx, `UPDATE watch_folder_items SET state='start', attempts=0, updated_at=now()
	 WHERE id=? AND owner_id=? AND state='held'`, id, owner)
}

// Discard drops the owner's held or started item (failed/discarded): a
// later drop of the same torrent is added again. A started item whose run
// already created Drive intents keeps them (cancel the pack in Downloads).
func (l *Ledger) Discard(ctx context.Context, id int64, owner int) error {
	return l.moveHeld(ctx, `UPDATE watch_folder_items SET state='failed', reason='discarded', updated_at=now()
	 WHERE id=? AND owner_id=? AND state IN ('held', 'start')`, id, owner)
}

func (l *Ledger) moveHeld(ctx context.Context, q string, id int64, owner int) error {
	res, err := l.db.ExecContext(ctx, q, id, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrHeldNotFound
	}
	return nil
}

// Started lists items their owners started, oldest first.
func (l *Ledger) Started(ctx context.Context, limit int) ([]LedgerRow, error) {
	return l.list(ctx, `SELECT `+ledgerCols+` FROM watch_folder_items WHERE state='start' ORDER BY updated_at, id LIMIT ?`, limit)
}

func (l *Ledger) list(ctx context.Context, q string, args ...any) ([]LedgerRow, error) {
	rows, err := l.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LedgerRow
	for rows.Next() {
		r, err := scanLedger(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
