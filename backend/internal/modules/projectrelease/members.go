package projectrelease

import (
	"context"
	"puppeteer/backend/internal/platform/fault"
)

// All membership and configuration writes serialize on the parent project.
// Resolve membership AFTER acquiring the lock, so a waiter sees committed revocation.
func (s *Service) access(ctx context.Context, actor, id string, write bool) (Project, error) {
	if !s.db.InTransaction(ctx) || !ValidID(id) {
		return Project{}, fault.Invalid
	}
	lock := " FOR SHARE"
	if write {
		lock = " FOR UPDATE"
	}
	p, err := scanProject(s.db.Row(ctx, `SELECT `+projectColumns+` FROM release_projects WHERE id=$1`+lock, id))
	if err != nil {
		return p, err
	}
	if p.OwnerID == actor {
		p.AccessRole = "owner"
		return p, nil
	}
	err = s.db.Row(ctx, `SELECT role FROM release_project_members WHERE project_id=$1 AND user_id=$2`, id, actor).Scan(&p.AccessRole)
	return p, err
}

type Member struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Enabled  bool   `json:"enabled"`
}
type Members struct {
	Items    []Member `json:"items"`
	Version  int64    `json:"version"`
	Archived bool     `json:"archived"`
}

func (s *Service) Members(ctx context.Context, actor, id string) (Members, error) {
	out := Members{Items: []Member{}}
	p, err := s.access(ctx, actor, id, false)
	if err != nil {
		return out, err
	}
	if p.AccessRole != "owner" {
		return out, fault.Denied
	}
	out.Version = p.Version
	out.Archived = p.Archived
	rows, err := s.db.Rows(ctx, `SELECT u.id,u.username,m.role,u.status='enabled' AND u.deleted_at IS NULL FROM release_project_members m JOIN users u ON u.id=m.user_id WHERE m.project_id=$1 ORDER BY u.username,u.id`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var v Member
		if err = rows.Scan(&v.UserID, &v.Username, &v.Role, &v.Enabled); err != nil {
			return out, err
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}
func (s *Service) MemberOwner(ctx context.Context, actor, id string, version int64, removing bool) (Project, error) {
	p, err := s.access(ctx, actor, id, true)
	if err != nil {
		return p, err
	}
	if p.AccessRole != "owner" {
		return p, fault.Denied
	}
	if version < 1 {
		return p, fault.Invalid
	}
	if p.Version != version || p.Archived && !removing {
		return p, fault.Conflict
	}
	return p, nil
}
func (s *Service) ChangeMember(ctx context.Context, actor, id, user, role string, version int64, create bool) error {
	p, err := s.MemberOwner(ctx, actor, id, version, role == "")
	if err != nil {
		return err
	}
	if !ValidID(user) || user == p.OwnerID || role != "" && role != "viewer" && role != "maintainer" {
		return fault.Invalid
	}
	if create {
		if role == "" {
			return fault.Invalid
		}
		var count int
		if err = s.db.Row(ctx, `SELECT count(*) FROM release_project_members WHERE project_id=$1`, id).Scan(&count); err != nil {
			return err
		}
		if count >= 100 {
			return fault.Conflict
		}
		_, err = s.db.Exec(ctx, `INSERT INTO release_project_members(project_id,user_id,role) VALUES($1,$2,$3)`, id, user, role)
	} else {
		var affected string
		if role == "" {
			err = s.db.Row(ctx, `DELETE FROM release_project_members WHERE project_id=$1 AND user_id=$2 RETURNING user_id`, id, user).Scan(&affected)
		} else {
			err = s.db.Row(ctx, `UPDATE release_project_members SET role=$3,updated_at=now() WHERE project_id=$1 AND user_id=$2 RETURNING user_id`, id, user, role).Scan(&affected)
		}
	}
	if err != nil {
		return err
	}
	if role == "" || role == "viewer" {
		// A later re-add or promotion must not silently revive earlier grants.
		if _, err = s.db.Exec(ctx, `UPDATE release_environments SET access_policy=access_policy || jsonb_build_object(
		 'configure',(access_policy->'configure')-$2::text,
		 'deploy',(access_policy->'deploy')-$2::text,
		 'operate',(access_policy->'operate')-$2::text,
		 'prepare',COALESCE(access_policy->'prepare','[]'::jsonb)-$2::text,
		 'approve',CASE WHEN $3='' THEN (access_policy->'approve')-$2::text ELSE access_policy->'approve' END),
		 version=version+1,updated_at=now()
		 WHERE project_id=$1 AND access_policy IS NOT NULL AND (
		  (access_policy->'configure') ? $2 OR (access_policy->'deploy') ? $2 OR (access_policy->'operate') ? $2 OR (access_policy->'prepare') ? $2 OR ($3='' AND (access_policy->'approve') ? $2))`, id, user, role); err != nil {
			return err
		}
	}
	return s.touchProject(ctx, id)
}
