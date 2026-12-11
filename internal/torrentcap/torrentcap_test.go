package torrentcap

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

const tinyTorrent = "d4:infod6:lengthi1e4:name1:a12:piece lengthi16384e6:pieces20:01234567890123456789ee"

func TestMaxBytesValues(t *testing.T) {
	if MaxBytes != 64<<20 {
		t.Fatalf("MaxBytes = %d, want 64 MiB", MaxBytes)
	}
	if got := int64(base64.StdEncoding.EncodedLen(int(MaxBytes))); MaxBase64Bytes != got {
		t.Fatalf("MaxBase64Bytes = %d, want %d", MaxBase64Bytes, got)
	}
	if MaxMultipartBytes <= MaxBytes {
		t.Fatalf("MaxMultipartBytes must leave room for the envelope")
	}
}

func TestTooLargeMessageNamesLimit(t *testing.T) {
	if !strings.HasPrefix(TooLargeMessage, "torrent file too large") || !strings.Contains(TooLargeMessage, "64 MiB") {
		t.Fatalf("TooLargeMessage = %q", TooLargeMessage)
	}
	if ErrTooLarge.Error() != TooLargeMessage {
		t.Fatalf("ErrTooLarge = %q", ErrTooLarge)
	}
}

func TestReadAllAtCapAndAbove(t *testing.T) {
	at, err := ReadAll(io.LimitReader(zeros{}, MaxBytes))
	if err != nil || int64(len(at)) != MaxBytes {
		t.Fatalf("at cap: len %d err %v", len(at), err)
	}
	if _, err := ReadAll(io.LimitReader(zeros{}, MaxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("above cap: err %v, want ErrTooLarge", err)
	}
}

func TestReadAllPropagatesReadError(t *testing.T) {
	boom := errors.New("boom")
	if _, err := ReadAll(io.MultiReader(strings.NewReader("x"), errReader{boom})); !errors.Is(err, boom) {
		t.Fatalf("err %v, want boom", err)
	}
}

func TestLoad(t *testing.T) {
	mi, err := Load(context.Background(), strings.NewReader(tinyTorrent))
	if err != nil || mi.HashInfoBytes().HexString() == "" {
		t.Fatalf("valid: mi %v err %v", mi, err)
	}
	if _, err := Load(context.Background(), strings.NewReader("not bencode")); err == nil || errors.Is(err, ErrTooLarge) {
		t.Fatalf("invalid: err %v, want a parse error", err)
	}
	big := io.MultiReader(strings.NewReader(tinyTorrent), io.LimitReader(zeros{}, MaxBytes))
	if _, err := Load(context.Background(), big); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversize: err %v, want ErrTooLarge (not a truncation parse error)", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestAcquireLarge(t *testing.T) {
	rel, err := AcquireLarge(context.Background(), LargeThreshold)
	if err != nil {
		t.Fatal(err)
	}
	rel() // small: no slot taken, release is a no-op

	var rels []func()
	for range maxLargeParses {
		r, err := AcquireLarge(context.Background(), LargeThreshold+1)
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := AcquireLarge(ctx, LargeThreshold+1); !errors.Is(err, ErrBusy) {
		t.Fatalf("full gate: err %v, want ErrBusy", err)
	}
	if r, err := AcquireLarge(context.Background(), 1); err != nil {
		t.Fatalf("small doc must bypass a full gate: %v", err)
	} else {
		r()
	}
	rels[0]()
	r, err := AcquireLarge(context.Background(), LargeThreshold+1)
	if err != nil {
		t.Fatalf("after a release: %v", err)
	}
	r()
	rels[1]()
}

// fillGate takes every parse slot and returns their releases.
func fillGate(t *testing.T) []func() {
	t.Helper()
	var rels []func()
	for range maxLargeParses {
		r, err := AcquireLarge(context.Background(), LargeThreshold+1)
		if err != nil {
			t.Fatal(err)
		}
		rels = append(rels, r)
	}
	return rels
}

// A live client must get its 503: the wait is bounded even when the request
// context never ends.
func TestAcquireLargeBoundedWait(t *testing.T) {
	old := largeWait
	largeWait = 20 * time.Millisecond
	t.Cleanup(func() { largeWait = old })
	rels := fillGate(t)
	defer func() {
		for _, r := range rels {
			r()
		}
	}()
	if _, err := AcquireLarge(context.Background(), LargeThreshold+1); !errors.Is(err, ErrBusy) {
		t.Fatalf("err %v, want ErrBusy after the bounded wait", err)
	}
	if len(largeWaiters) != maxLargeParses {
		t.Fatalf("a timed-out waiter must give its place back: %d held", len(largeWaiters))
	}
}

// Past maxLargeWaiters a caller is refused at once instead of queueing (and
// holding its already-read body in memory).
func TestAcquireLargeWaiterCap(t *testing.T) {
	rels := fillGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, maxLargeWaiters)
	for range maxLargeWaiters {
		go func() {
			_, err := AcquireLarge(ctx, LargeThreshold+1)
			done <- err
		}()
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(largeWaiters) < maxLargeParses+maxLargeWaiters && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	if _, err := AcquireLarge(context.Background(), LargeThreshold+1); !errors.Is(err, ErrBusy) || time.Since(start) > time.Second {
		t.Fatalf("err %v after %v, want an immediate ErrBusy", err, time.Since(start))
	}
	cancel()
	for range maxLargeWaiters {
		if err := <-done; !errors.Is(err, ErrBusy) {
			t.Fatalf("cancelled waiter: err %v", err)
		}
	}
	for _, r := range rels {
		r()
	}
	if len(largeWaiters) != 0 || len(largeParses) != 0 {
		t.Fatalf("gate not drained: waiters %d parses %d", len(largeWaiters), len(largeParses))
	}
}

func TestParse(t *testing.T) {
	if _, err := Parse(context.Background(), []byte(tinyTorrent)); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(context.Background(), make([]byte, MaxBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err %v, want ErrTooLarge", err)
	}
	rels := fillGate(t)
	defer func() {
		for _, r := range rels {
			r()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := Parse(ctx, make([]byte, LargeThreshold+1)); !errors.Is(err, ErrBusy) {
		t.Fatalf("full gate: err %v, want ErrBusy", err)
	}
}
