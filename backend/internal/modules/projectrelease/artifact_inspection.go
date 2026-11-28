package projectrelease

import (
	"context"
	"encoding/json"
)

// Reinspection persists evidence even for a legacy conflicting artifact, without
// changing its immutable bytes, declaration or any existing unit reference.
func (s *Service) InspectStoredArtifact(ctx context.Context, actor, projectID, id string) (Artifact, error) {
	var out Artifact
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return out, err
	}
	artifact, data, err := s.ArtifactData(ctx, actor, projectID, id)
	if err != nil {
		return out, err
	}
	info, err := InspectArtifact(ctx, data)
	if err != nil {
		return out, err
	}
	report := BuildPlatformReport(info, artifact.TargetOS, artifact.TargetArch)
	raw, err := json.Marshal(report)
	if err != nil {
		return out, err
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_artifacts SET platform_report=$2 WHERE id=$1`, id, raw); err != nil {
		return out, err
	}
	if err = s.touchProject(ctx, projectID); err != nil {
		return out, err
	}
	return scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.id=$1`, id))
}
