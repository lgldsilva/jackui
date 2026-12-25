package publicationdrive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
)

const published20 = "0123456789abcdefghij"

// scripted opens published20 at the asked offset; each open lets through at
// most the scripted number of bytes and then ends with cut.
type scripted struct {
	allow   []int
	cut     error
	openErr error
	offsets []int64
}

func (s *scripted) open(_ context.Context, offset int64) (io.ReadCloser, error) {
	s.offsets = append(s.offsets, offset)
	if s.openErr != nil {
		return nil, s.openErr
	}
	rest := published20[offset:]
	if n := len(s.offsets) - 1; n < len(s.allow) && s.allow[n] < len(rest) {
		rest = rest[:s.allow[n]]
		return io.NopCloser(io.MultiReader(strings.NewReader(rest), iotest.ErrReader(s.cut))), nil
	}
	return io.NopCloser(strings.NewReader(rest)), nil
}

func (s *scripted) reader() *ResumingReader {
	return &ResumingReader{Ctx: context.Background(), Size: int64(len(published20)), Open: s.open,
		Authorize: func(context.Context) error { return nil }}
}

func TestResumingReaderGoesOnWhereABodyEnded(t *testing.T) {
	for name, cut := range map[string]error{"stalled": ErrStalled, "short": io.EOF, "broken": io.ErrUnexpectedEOF} {
		s := &scripted{allow: []int{7, 0, 0, 5}, cut: cut}
		r := s.reader()
		got, err := io.ReadAll(r)
		if err != nil || string(got) != published20 || r.Err() != nil {
			t.Errorf("%s: %q, err %v", name, got, err)
		}
		if want := []int64{0, 7, 7, 7, 12}; len(s.offsets) != len(want) || s.offsets[1] != 7 || s.offsets[4] != 12 {
			t.Errorf("%s: opened at %v, want %v", name, s.offsets, want)
		}
		if r.Close() != nil {
			t.Error("close")
		}
	}
}

func TestResumingReaderGivesUpWithoutProgress(t *testing.T) {
	s := &scripted{allow: make([]int, 50), cut: io.EOF}
	r := s.reader()
	if got, err := io.ReadAll(r); !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != 0 || !errors.Is(r.Err(), io.ErrUnexpectedEOF) {
		t.Fatalf("%q, err %v", got, err)
	}
	if len(s.offsets) != 1+maxReopens {
		t.Fatalf("opened %d times", len(s.offsets))
	}
}

func TestResumingReaderNeverInsistsOnARefusal(t *testing.T) {
	throttled := &apiError{status: http.StatusTooManyRequests}
	for _, final := range []error{ErrNotGranted, drivecrypt.ErrCorrupt, ErrCryptKeyMissing, throttled} {
		s := &scripted{openErr: final}
		if _, err := io.ReadAll(s.reader()); !errors.Is(err, final) || len(s.offsets) != 1 {
			t.Errorf("%v: err %v after %d opens", final, err, len(s.offsets))
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &scripted{allow: []int{0}, cut: ErrStalled}
	r := s.reader()
	r.Ctx = ctx
	if _, err := io.ReadAll(r); err == nil || len(s.offsets) != 1 {
		t.Errorf("the browser is gone: err %v after %d opens", err, len(s.offsets))
	}
}

func TestResumingReaderStopsWhenRevoked(t *testing.T) {
	s := &scripted{}
	r := s.reader()
	asked := 0
	r.Authorize = func(context.Context) error {
		if asked++; asked > 2 {
			return ErrNotGranted
		}
		return nil
	}
	got, err := io.ReadAll(iotest.OneByteReader(r))
	if !errors.Is(err, ErrNotGranted) || string(got) != "01" {
		t.Fatalf("%q, err %v", got, err)
	}
}

func TestResumingReaderSeeks(t *testing.T) {
	s := &scripted{}
	r := s.reader()
	if n, err := r.Seek(0, io.SeekEnd); err != nil || n != 20 {
		t.Fatalf("size %d, %v", n, err)
	}
	if err := r.Start(); err != nil || len(s.offsets) != 0 {
		t.Fatalf("nothing to open at the end: %v, %v", s.offsets, err)
	}
	if _, err := r.Seek(-25, io.SeekCurrent); err == nil {
		t.Fatal("negative position accepted")
	}
	if n, err := r.Seek(18, io.SeekStart); err != nil || n != 18 {
		t.Fatalf("at %d, %v", n, err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "ij" {
		t.Fatalf("%q, %v", got, err)
	}
}
