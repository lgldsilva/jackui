package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
)

type resourceRule struct {
	Path    *string  `json:"path"`
	Actions []string `json:"actions"`
	Deny    *bool    `json:"deny"`
	Key     string   `json:"-"`
}
type resourceSet struct {
	UserID  int            `json:"userId"`
	Mount   string         `json:"mount"`
	Rules   []resourceRule `json:"rules"`
	Version *int64         `json:"version"`
}

var folderActions = set("list", Play, Export, "upload", "create", "edit", "rename", "move", "delete", Share, Drive)

func (rs resourceSet) valid() bool {
	if rs.UserID <= 0 || rs.Mount == "" || rs.Version == nil || *rs.Version < 0 || rs.Rules == nil || len(rs.Rules) > 512 {
		return false
	}
	for _, r := range rs.Rules {
		if r.Path == nil || !validFolderPath(*r.Path) || r.Deny == nil || len(r.Actions) == 0 {
			return false
		}
		seen := map[string]bool{}
		for _, action := range r.Actions {
			if !folderActions[action] || seen[action] {
				return false
			}
			seen[action] = true
		}
	}
	return true
}

func (s *Service) resources(c *gin.Context) {
	if _, err := folderCaller(c, s.DB, Admin); err != nil {
		s.folderReply(c, nil, err)
		return
	}
	list, err := s.readResources(c.Request.Context())
	s.folderReply(c, list, err)
}

// A single statement keeps a version and its rows from different revisions
// from ever appearing in the same editor.
func (s *Service) readResources(ctx context.Context) ([]resourceSet, error) {
	if s.Browser == nil {
		return nil, ErrUnavailable
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT v.user_id,v.mount,v.version,r.path,array_to_json(r.actions),r.deny,COALESCE(r.mount_key,'')
FROM resource_versions v LEFT JOIN resource_permissions r USING(user_id,mount)
ORDER BY v.user_id,v.mount,r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []resourceSet{}
	for rows.Next() {
		var rs resourceSet
		var r resourceRule
		var raw []byte
		if err = rows.Scan(&rs.UserID, &rs.Mount, &rs.Version, &r.Path, &raw, &r.Deny, &r.Key); err != nil {
			return nil, err
		}
		key, e := mountFingerprint(s.Browser, rs.Mount)
		if e != nil || s.Browser.IsUserSubpath(rs.Mount) {
			continue
		}
		list = includeResourceSet(list, rs)
		i := len(list) - 1
		if r.Path == nil || (!*r.Deny && key != r.Key) {
			continue
		}
		if err = json.Unmarshal(raw, &r.Actions); err != nil {
			return nil, err
		}
		list[i].Rules = append(list[i].Rules, r)
	}
	return list, rows.Err()
}

func (s *Service) replaceResources(c *gin.Context) {
	var rs resourceSet
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	if c.ShouldBindJSON(&rs) != nil || !rs.valid() {
		s.folderReply(c, nil, errBadFolder)
		return
	}
	err := s.changeFolder(c, Admin, func(ctx context.Context, tx *sql.Tx, _ folderActor) (Audit, error) {
		if s.Browser == nil || s.Browser.IsUserSubpath(rs.Mount) {
			return Audit{}, errBadFolder
		}
		key, err := mountFingerprint(s.Browser, rs.Mount)
		if err != nil {
			return Audit{}, errBadFolder
		}
		if err = rs.save(ctx, tx, key); err != nil {
			return Audit{}, err
		}
		return Audit{Subject: rs.UserID, Operation: "resources.update", Ref: key}, nil
	})
	s.folderReply(c, rs, err)
}

func (rs *resourceSet) save(ctx context.Context, tx *sql.Tx, key string) error {
	e, err := loadSubject(ctx, tx, rs.UserID)
	if err != nil {
		return err
	}
	if e.subject.Status == "missing" {
		return ErrNotFound
	}
	var version int64
	err = tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT version FROM resource_versions WHERE user_id=$1 AND mount=$2),0)`, rs.UserID, rs.Mount).Scan(&version)
	if err != nil {
		return err
	}
	if version != *rs.Version {
		return ErrStale
	}
	version++
	rs.Version = &version
	_, err = tx.ExecContext(ctx, `INSERT INTO resource_versions (user_id,mount,version) VALUES ($1,$2,$3)
ON CONFLICT(user_id,mount) DO UPDATE SET version=EXCLUDED.version`, rs.UserID, rs.Mount, version)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM resource_permissions WHERE user_id=$1 AND mount=$2`, rs.UserID, rs.Mount); err != nil {
		return err
	}
	raw, err := json.Marshal(rs.Rules)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO resource_permissions (user_id,mount,mount_key,path,actions,deny)
SELECT $1,$2,$3,path,actions,deny FROM jsonb_to_recordset($4::jsonb) AS r(path text,actions text[],deny boolean)`, rs.UserID, rs.Mount, key, string(raw))
	return err
}

func includeResourceSet(list []resourceSet, rs resourceSet) []resourceSet {
	i := len(list) - 1
	if i >= 0 && list[i].UserID == rs.UserID && list[i].Mount == rs.Mount {
		return list
	}
	rs.Rules = []resourceRule{}
	return append(list, rs)
}
