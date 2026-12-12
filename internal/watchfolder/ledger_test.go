package watchfolder

import (
	"context"
	"testing"

	"github.com/lgldsilva/jackui/internal/dbtest"
)

const hashA = "0123456789abcdef0123456789abcdef01234567"

func newLedger(t *testing.T) *Ledger {
	t.Helper()
	pool := dbtest.NewDB(t)
	dbtest.SeedUsers(t, pool, 1)
	return NewLedger(pool)
}

func ledgerRow(token string) LedgerRow {
	return LedgerRow{InfoHash: hashA, Destination: "local:/b", Alias: "homelab", Token: token,
		ProcessingPath: "_processing/homelab/" + token + "__a.torrent", FileName: "a.torrent", OwnerID: 1, FileCount: 2, TotalSize: 10}
}

func TestLedgerClaimLifecycle(t *testing.T) {
	l := newLedger(t)
	ctx := context.Background()
	alive := func(string) bool { return false }
	row, out, err := l.Claim(ctx, ledgerRow("aaaaaaaaaaaaaaaa"), alive)
	if err != nil || out != claimFresh || row.State != StateClaimed || row.BackendCalled {
		t.Fatalf("fresh %+v %v %v", row, out, err)
	}
	if _, out, _ := l.Claim(ctx, ledgerRow("aaaaaaaaaaaaaaaa"), alive); out != claimResume {
		t.Fatalf("same token must resume, got %v", out)
	}
	// Another drop while the first claim's file is gone: take over.
	row, out, err = l.Claim(ctx, ledgerRow("bbbbbbbbbbbbbbbb"), alive)
	if err != nil || out != claimFresh || row.Token != "bbbbbbbbbbbbbbbb" {
		t.Fatalf("orphan takeover %+v %v %v", row, out, err)
	}
	// ... but not while it is still in _processing.
	if _, out, _ := l.Claim(ctx, ledgerRow("cccccccccccccccc"), func(string) bool { return true }); out != claimBusy {
		t.Fatalf("live claim must be busy, got %v", out)
	}
	if n, err := l.MarkCalled(ctx, "bbbbbbbbbbbbbbbb"); err != nil || n != 1 {
		t.Fatal(err)
	}
	if err := l.Finish(ctx, nil, "bbbbbbbbbbbbbbbb", StateFailed, ReasonDriveUnavailable, 0, 0); err != nil {
		t.Fatal(err)
	}
	got, ok, err := l.ByToken(ctx, "bbbbbbbbbbbbbbbb")
	if err != nil || !ok || got.State != StateFailed || got.Reason != ReasonDriveUnavailable || !got.BackendCalled {
		t.Fatalf("by token %+v %v %v", got, ok, err)
	}
	// A failed row is retried by the next drop (moving the file back).
	row, out, err = l.Claim(ctx, ledgerRow("dddddddddddddddd"), alive)
	if err != nil || out != claimFresh || row.Reason != "" || row.BackendCalled {
		t.Fatalf("retry after failure %+v %v %v", row, out, err)
	}
	if err := l.Finish(ctx, nil, "dddddddddddddddd", StateAdded, "", 42, 0); err != nil {
		t.Fatal(err)
	}
	got, _, _ = l.ByToken(ctx, "dddddddddddddddd")
	if got.DownloadID != 42 || got.FailedFiles != 0 || got.State != StateAdded {
		t.Fatalf("added row %+v", got)
	}
	// Added → any later drop is a duplicate, whatever its file state.
	if _, out, _ := l.Claim(ctx, ledgerRow("eeeeeeeeeeeeeeee"), alive); out != claimDuplicate {
		t.Fatalf("added must make later drops duplicates, got %v", out)
	}
	if _, ok, err := l.ByToken(ctx, "ffffffffffffffff"); ok || err != nil {
		t.Fatalf("unknown token %v %v", ok, err)
	}
	other := ledgerRow("ffffffffffffffff")
	other.Destination = "drive:a/l"
	if _, out, err := l.Claim(ctx, other, alive); err != nil || out != claimFresh {
		t.Fatalf("another destination is another item: %v %v", out, err)
	}
}

func TestLedgerFinishUnknownToken(t *testing.T) {
	l := newLedger(t)
	if err := l.Finish(context.Background(), nil, "0000000000000000", StateAdded, "", 0, 0); err == nil {
		t.Fatal("finishing an unknown token must error")
	}
	if _, err := l.MarkCalled(context.Background(), "0000000000000000"); err == nil {
		t.Fatal("marking an unknown token must error")
	}
}

func TestPGLockIsExclusive(t *testing.T) {
	pool := dbtest.NewDB(t)
	a, b := NewPGLock(pool), NewPGLock(pool)
	ctx := context.Background()
	release, ok, err := a.TryLock(ctx)
	if err != nil || !ok {
		t.Fatalf("first lock %v %v", ok, err)
	}
	if _, ok, err := b.TryLock(ctx); err != nil || ok {
		t.Fatalf("second lock must fail while held: %v %v", ok, err)
	}
	release()
	release2, ok, err := b.TryLock(ctx)
	if err != nil || !ok {
		t.Fatalf("lock after release %v %v", ok, err)
	}
	release2()
}
