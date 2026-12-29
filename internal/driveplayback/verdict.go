package driveplayback

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lgldsilva/jackui/internal/access"
	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/dbutil"
	"github.com/lgldsilva/jackui/internal/privateroots"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// question is who wants to play what, with the copies found when they asked.
type question struct {
	user   int
	target target
	copies []driveCopy
}

// allowed: a grant to one of the destinations, being an administrator, or a
// finished download of one's own. onDisk also asks for that download's file. An
// error means nobody could tell; it never hides a yes.
func (g *Guard) allowed(ctx context.Context, q question, onDisk bool) (bool, error) {
	if q.target.export {
		return g.exportable(ctx, q)
	}
	ok, grantErr := g.granted(ctx, q)
	if ok {
		return true, nil
	}
	ok, adminErr := g.admin(ctx, q.user)
	if ok {
		return true, nil
	}
	ok, ownErr := g.owns(ctx, q, onDisk)
	if ok {
		return true, nil
	}
	return false, errors.Join(grantErr, adminErr, ownErr)
}

// exportable: every copy must be granted. Neither being an administrator nor
// another copy grants a file export.
func (g *Guard) exportable(ctx context.Context, q question) (bool, error) {
	for _, held := range q.copies {
		one := q
		one.copies = []driveCopy{held}
		if ok, err := g.granted(ctx, one); !ok {
			return false, err
		}
	}
	return true, nil
}

func (g *Guard) granted(ctx context.Context, q question) (bool, error) {
	asked := map[publicationintent.Authorization]bool{}
	var outage error
	private := false
	for _, c := range q.copies {
		inside, mine, err := g.ownFolder(ctx, q.user, c.path)
		private = private || inside
		if err != nil {
			outage = err
		}
		if inside && !mine {
			continue
		}
		for _, d := range c.dests {
			bind := publicationintent.Authorization{PrincipalID: int64(q.user), AccountID: d.account, DestinationID: d.logical}
			if asked[bind] {
				continue
			}
			asked[bind] = true
			err := g.grants.Authorize(ctx, bind)
			if err == nil {
				return true, nil
			}
			if !errors.Is(err, publicationintent.ErrAuthorizationRefused) {
				outage = err
			}
		}
	}
	if private && !q.target.export {
		ok, err := g.published(ctx, q)
		return ok, errors.Join(outage, err)
	}
	return false, outage
}

// ownFolder reports whether path is in a private folder, and in the user's own:
// the grant opens the destination, not everybody's folder in it.
func (g *Guard) ownFolder(ctx context.Context, user int, path string) (inside, mine bool, err error) {
	folder, inside := privateroots.Default.Folder(path)
	if !inside {
		return false, false, nil
	}
	mine, err = g.holds(ctx, user, folder)
	return true, mine, err
}

// admin reads the account, never the token, and without the ceiling of a paired
// device: an administrator plays on the TV too.
func (g *Guard) admin(ctx context.Context, user int) (bool, error) {
	if g.Access != nil {
		view, err := g.Access.ViewFor(ctx, user, false)
		if errors.Is(err, access.ErrNotFound) {
			return false, nil
		}
		return err == nil && view.Permissions[access.Admin], err
	}
	var role auth.Role
	var status auth.Status
	err := dbutil.ReaderFrom(ctx, g.DB).QueryRowContext(ctx, `SELECT role, status FROM users WHERE id = $1`, user).Scan(&role, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && role == auth.RoleAdmin && (status == auth.StatusActive || status == auth.StatusLegacyActive), err
}

// owns: the row is enough on an edge, whose downloads live on the primary.
func (g *Guard) owns(ctx context.Context, q question, onDisk bool) (bool, error) {
	rows, err := g.rows(ctx, q.target)
	if err != nil {
		return false, err
	}
	own := ownRows(rows, q.user, g.drive.holds)
	if len(own) == 0 || !onDisk {
		return len(own) > 0, nil
	}
	if q.target.art {
		return g.anyOnDisk(own), nil
	}
	return g.fileOnDisk(ctx, q, own)
}
