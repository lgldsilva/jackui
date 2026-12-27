// Package seedgoal accounts for observed seed intervals, never tracker credit.
package seedgoal

import (
	"math/bits"
	"net/url"
	"slices"
	"strings"
	"time"
)

const target = 76 * 3600

type Key struct {
	Owner int64
	Hash  string
}

type goal struct {
	packed []byte
	Key
	Whole                                      bool
	LastValid                                  *time.Time
	Continuity                                 int64
	Incomplete                                 []int64
	newPending                                 bool
	Initial                                    []int64
	Selected, Pending                          []int
	Progress                                   progress
	Generation, Total, Size, Seconds, Uploaded int64
	Unknown                                    bool
	Eligible, Warned                           int
	Met, Until, Growth, Stopped, Removed       *time.Time
	Reason                                     string
}

func Amigos(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return h == "amigos-share.club" || strings.HasSuffix(h, ".amigos-share.club")
}

func partial(n, total int64) int {
	if n > 0 && total == 0 {
		return 1
	}
	if n > total/10 {
		return 2
	}
	return 0
}

// Floor the earned hundredths, so even a one-byte shortfall rounds up.
func ratio(n, d int64) float64 {
	hi, lo := bits.Mul64(uint64(n), 100)
	if hi >= uint64(d) {
		return 0
	}
	q, _ := bits.Div64(hi, lo, uint64(d))
	return float64(105-min(q, 105)) / 100
}

func (g *goal) remaining() *float64 {
	d := max(g.Size, g.Progress.unique())
	if d <= 0 || g.Eligible != 2 || len(g.Selected) > 0 && g.Size == 0 {
		return nil
	}
	return new(ratio(g.Uploaded, d))
}

func (g *goal) met() bool {
	r := g.remaining()
	return len(g.Pending) == 0 && g.Eligible == 2 && (g.Seconds >= target || r != nil && *r == 0)
}

type sample struct {
	selected                         []int
	at                               time.Time
	handle                           any
	generation, uploaded, continuity int64
}

func (g *goal) credit(a, b sample) {
	elapsed := b.at.Sub(a.at)
	if !slices.Equal(a.selected, b.selected) || a.handle == nil || a.handle != b.handle || a.generation != b.generation || a.continuity != b.continuity {
		return
	}
	if elapsed <= 0 || elapsed > 120*time.Second || b.uploaded < a.uploaded {
		return
	}
	// Compare at PostgreSQL timestamp precision, including a rounded-up prior end.
	start, end := a.at.UTC().Round(time.Microsecond), b.at.UTC().Round(time.Microsecond)
	if !end.After(start) || g.Until != nil && start.Before(*g.Until) {
		return
	}
	g.Seconds = sum(g.Seconds, int64(elapsed/time.Second))
	g.Uploaded = sum(g.Uploaded, b.uploaded-a.uploaded)
	g.Until = &end
}
