package seedgoal

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lgldsilva/jackui/internal/push"
)

type Notice struct {
	Owner       int
	Title, Body string
}

type group struct{ owner, level int }
type alerts map[group]map[string]int

func (a alerts) add(g *goal, now time.Time) {
	hours := now.Sub(*g.Stopped)
	level := 0
	if hours >= 18*time.Hour {
		level = 2
	} else if hours >= 3*time.Hour {
		level = 1
	}
	if level <= g.Warned {
		return
	}
	g.Warned = level
	key := group{int(g.Owner), level}
	if a[key] == nil {
		a[key] = map[string]int{}
	}
	reason := g.Reason
	if g.Eligible == 1 {
		reason = "possible: " + reason
	}
	a[key][reason]++
}

func (a alerts) insert(ctx context.Context, tx *sql.Tx) ([]Notice, error) {
	var out []Notice
	for k, counts := range a {
		var parts []string
		for _, reason := range slices.Sorted(maps.Keys(counts)) {
			parts = append(parts, fmt.Sprintf("%s: %d", reason, counts[reason]))
		}
		n := Notice{k.owner, fmt.Sprintf("Amigos Share: seed stopped ≥ %d h", []int{0, 3, 18}[k.level]), strings.Join(parts, ", ") + " — /downloads"}
		if err := push.AddNotificationTx(ctx, tx, n.Owner, n.Title, n.Body); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}
