package projectrelease

import (
	"context"

	"puppeteer/backend/internal/platform/fault"
)

// The parent project is locked by the caller. Versions referenced by plans and
// runs are protected transitively through the version-item foreign key.
func (s *Service) pruneArtifacts(ctx context.Context, projectID, incomingID string) ([]string, error) {
	rows, err := s.db.Rows(ctx, `WITH ranked AS (
 SELECT a.id, p.artifact_keep_count, row_number() OVER (
   PARTITION BY a.component_id,a.target_os,a.target_arch
   ORDER BY (a.id::text=$2) DESC,a.created_at DESC,a.id DESC) AS position
 FROM release_artifacts a JOIN release_projects p ON p.id=a.project_id
 WHERE a.project_id=$1 AND p.artifact_keep_count>0
) DELETE FROM release_artifacts a USING ranked r
 WHERE a.id=r.id AND r.position>r.artifact_keep_count
 AND NOT EXISTS (SELECT 1 FROM release_units u WHERE u.artifact_id=a.id)
 AND NOT EXISTS (SELECT 1 FROM release_version_items i WHERE i.artifact_id=a.id)
 RETURNING a.id`, projectID, incomingID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var removed []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		removed = append(removed, id)
	}
	return removed, rows.Err()
}

func (s *Service) SetArtifactRetention(ctx context.Context, actor, projectID string, version int64, keep int) ([]string, error) {
	if !ValidID(projectID) || version < 1 || keep < 0 || keep > MaxArtifacts {
		return nil, fault.Invalid
	}
	p, err := s.lock(ctx, actor, projectID)
	if err != nil {
		return nil, err
	}
	if p.AccessRole != "owner" {
		return nil, fault.Denied
	}
	if p.Archived || p.Version != version {
		return nil, fault.Conflict
	}
	if _, err := s.db.Exec(ctx, `UPDATE release_projects SET artifact_keep_count=$2,version=version+1,updated_at=now() WHERE id=$1`, projectID, keep); err != nil {
		return nil, err
	}
	return s.pruneArtifacts(ctx, projectID, "")
}
