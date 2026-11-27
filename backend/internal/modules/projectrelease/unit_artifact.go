package projectrelease

import (
	"context"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"strings"
)

type UnitArtifact struct {
	Unit     Unit      `json:"unit"`
	Artifact *Artifact `json:"artifact"`
	CanEdit  bool      `json:"canEdit"`
}
type UnitArtifactInput struct {
	ArtifactID string `json:"artifactId"`
	SHA256     string `json:"sha256"`
	Version    int64  `json:"version"`
}

func (s *Service) UnitArtifact(ctx context.Context, actor, projectID, unitID string) (UnitArtifact, error) {
	var out UnitArtifact
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	if !ValidID(unitID) {
		return out, fault.Invalid
	}
	out.Unit, err = scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID))
	if err != nil {
		return out, err
	}
	if out.Unit.ArtifactID != "" {
		artifact, e := scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.project_id=$1 AND a.id=$2`, projectID, out.Unit.ArtifactID))
		if e != nil {
			return out, e
		}
		out.Artifact = &artifact
	}
	env, err := s.environment(ctx, projectID, out.Unit.EnvironmentID)
	if err != nil {
		return out, err
	}
	out.CanEdit = environmentAllowed(p, env, actor, "configure")
	return out, nil
}

// Parent lock serializes selection, deletion, configuration and membership changes.
// Selection verifies the bytes now; it is not evidence of deployment or health.
func (s *Service) SaveUnitArtifact(ctx context.Context, actor, projectID, unitID string, in UnitArtifactInput, clear bool) error {
	if err := s.editUnitTargets(ctx, actor, projectID, unitID, in.Version); err != nil {
		return err
	}
	unit, err := scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, unitID))
	if err != nil {
		return err
	}
	var selected any
	if !clear {
		if !ValidID(in.ArtifactID) || !artifactHash.MatchString(in.SHA256) {
			return fault.Invalid
		}
		artifact, e := scanArtifact(s.db.Row(ctx, `SELECT `+artifactColumns+` FROM release_artifacts a WHERE a.project_id=$1 AND a.id=$2`, projectID, in.ArtifactID))
		if e != nil {
			return e
		}
		if artifact.ComponentID != unit.ComponentID || artifact.TargetOS != unit.TargetOS || artifact.TargetArch != unit.TargetArch || artifact.SHA256 != in.SHA256 {
			return fault.Invalid
		}
		// This call rechecks the complete content digest, not just byte counts.
		_, data, e := s.ArtifactData(ctx, actor, projectID, in.ArtifactID)
		if e != nil {
			return e
		}
		info, e := InspectArtifact(ctx, data)
		if e != nil {
			return e
		}
		report := BuildPlatformReport(info, unit.TargetOS, unit.TargetArch)
		if e = report.Validate(); e != nil {
			return e
		}
		raw, e := json.Marshal(report)
		if e != nil {
			return e
		}
		if _, e = s.db.Exec(ctx, `UPDATE release_artifacts SET platform_report=$2 WHERE id=$1`, in.ArtifactID, raw); e != nil {
			return e
		}
		selected = strings.ToLower(in.ArtifactID)
	}
	if _, err = s.db.Exec(ctx, `UPDATE release_units SET artifact_id=$3,version=version+1,updated_at=now() WHERE project_id=$1 AND id=$2`, projectID, unitID, selected); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
