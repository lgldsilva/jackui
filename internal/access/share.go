package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"
)

type shareView struct {
	ID       int64    `json:"id"`
	Username string   `json:"username"`
	Mount    string   `json:"mount"`
	Path     string   `json:"path"`
	Actions  []string `json:"actions"`
	Incoming bool     `json:"incoming"`
}

type grant struct {
	shareView
	ownerID, userID int
	owner, key      string
}

func (g grant) view(actor int) shareView {
	v := g.shareView
	if actor == g.userID {
		v.Incoming = true
		v.Username = g.owner
		if v.Path != "" {
			v.Path = path.Base(v.Path)
		}
	}
	return v
}

// shareRequest reads the folder a share names. An empty path is the whole
// personal root, and a share always names a folder inside it.
func shareRequest(c *gin.Context) (grant, bool) {
	var body struct {
		Username string   `json:"username"`
		Mount    string   `json:"mount"`
		Path     *string  `json:"path"`
		Actions  []string `json:"actions"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	if c.ShouldBindJSON(&body) != nil || body.Path == nil || *body.Path == "" || len(*body.Path) > 1024 || !sharePath(*body.Path) {
		return grant{}, false
	}
	if !slices.Equal(body.Actions, []string{"list", Play}) && !slices.Equal(body.Actions, []string{"list"}) {
		return grant{}, false
	}
	return grant{shareView: shareView{Username: body.Username, Mount: body.Mount, Path: *body.Path, Actions: body.Actions}}, true
}

func (s *Service) createShare(c *gin.Context) {
	g, ok := shareRequest(c)
	if !ok {
		s.folderReply(c, nil, errBadFolder)
		return
	}
	err := s.changeFolder(c, Share, func(ctx context.Context, tx *sql.Tx, actor folderActor) (Audit, error) {
		g.ownerID = actor.id
		err := tx.QueryRowContext(ctx, `SELECT o.username,u.id FROM users o,users u WHERE o.id=$1 AND u.username=$2 AND u.id<>o.id AND u.id>0 FOR UPDATE`, actor.id, g.Username).Scan(&g.owner, &g.userID)
		if errors.Is(err, sql.ErrNoRows) {
			return Audit{}, errBadFolder
		}
		if err != nil {
			return Audit{}, err
		}
		if err = s.allowGrant(ctx, tx, g); err != nil {
			return Audit{}, err
		}
		root, key, err := s.shareRoot(g)
		if err != nil {
			return Audit{}, errBadFolder
		}
		_ = root.Close()
		raw, err := json.Marshal(g.Actions)
		if err != nil {
			return Audit{}, err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO shares(owner_id,user_id,mount,mount_key,path,actions)
 VALUES($1,$2,$3,$4,$5,ARRAY(SELECT jsonb_array_elements_text($6::jsonb)))
 ON CONFLICT DO NOTHING RETURNING id`, actor.id, g.userID, g.Mount, key, g.Path, string(raw)).Scan(&g.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return Audit{}, ErrStale
		}
		return Audit{Subject: g.userID, Operation: "shares.create", Ref: strconv.FormatInt(g.ID, 10)}, err
	})
	s.folderReply(c, g.shareView, err)
}

func (s *Service) revokeShare(c *gin.Context) {
	id, ok := folderID(c)
	if !ok {
		return
	}
	err := s.changeFolder(c, Share, func(ctx context.Context, tx *sql.Tx, actor folderActor) (Audit, error) {
		var uid int
		err := tx.QueryRowContext(ctx, `DELETE FROM shares WHERE id=$1 AND owner_id=$2 RETURNING user_id`, id, actor.id).Scan(&uid)
		return Audit{Subject: uid, Operation: "shares.revoke", Ref: strconv.FormatInt(id, 10)}, err
	})
	if err != nil {
		s.folderReply(c, nil, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// Both queries select the columns in the order readGrant scans them.
const actorGrantsQuery = `SELECT s.id,s.mount,s.path,array_to_json(s.actions),s.mount_key,o.id,o.username,u.id,u.username
FROM shares s JOIN users o ON s.owner_id=o.id JOIN users u ON s.user_id=u.id
WHERE (s.owner_id=$1 AND $2) OR (s.user_id=$1 AND $3) ORDER BY s.id`

const activeGrantQuery = `SELECT s.id,s.mount,s.path,array_to_json(s.actions),s.mount_key,o.id,o.username,u.id,u.username
FROM shares s JOIN users o ON s.owner_id=o.id JOIN users u ON s.user_id=u.id
WHERE s.id=$1 AND s.user_id=$2 AND EXISTS (SELECT 1 FROM access_policy WHERE id=1 AND active)`

func readGrant(row interface{ Scan(...any) error }) (grant, error) {
	var g grant
	var raw []byte
	if err := row.Scan(&g.ID, &g.Mount, &g.Path, &raw, &g.key, &g.ownerID, &g.owner, &g.userID, &g.Username); err != nil {
		return g, err
	}
	return g, json.Unmarshal(raw, &g.Actions)
}

func (s *Service) grants(ctx context.Context, actor folderActor) ([]grant, error) {
	rows, err := s.DB.QueryContext(ctx, actorGrantsQuery, actor.id, actor.rights[Share], actor.rights[Play])
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []grant
	for rows.Next() {
		g, err := readGrant(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, g)
	}
	return result, rows.Err()
}

func (s *Service) listShares(c *gin.Context) {
	actor, err := folderCaller(c, s.DB, Self)
	if err != nil {
		s.folderReply(c, nil, err)
		return
	}
	ctx := c.Request.Context()
	grants, err := s.grants(ctx, actor)
	if err != nil {
		s.folderReply(c, nil, err)
		return
	}
	list := []shareView{}
	for _, g := range grants {
		// Owners can still revoke a stale or no longer playable grant.
		if actor.id == g.userID {
			if err = s.allowGrant(ctx, s.DB, g); err != nil {
				if errors.Is(err, errAbsentShare) {
					continue
				}
				s.folderReply(c, nil, err)
				return
			}
			dir, _, err := s.shareRoot(g)
			if err != nil {
				continue
			}
			_ = dir.Close()
		}
		list = append(list, g.view(actor.id))
	}
	s.folderReply(c, list, nil)
}

func (s *Service) allowGrant(ctx context.Context, q querier, g grant) error {
	owner, err := loadSubject(ctx, q, g.ownerID)
	if err != nil {
		return err
	}
	recipient, err := loadSubject(ctx, q, g.userID)
	if err != nil {
		return err
	}
	rights := Effective(owner.subject, true)
	if !rights[Share] || (slices.Contains(g.Actions, Play) && !rights[Play]) || !Effective(recipient.subject, true)[Play] {
		return errAbsentShare
	}
	return nil
}
