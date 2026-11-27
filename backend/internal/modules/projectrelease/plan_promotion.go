package projectrelease

import (
	"context"
	"errors"

	"puppeteer/backend/internal/platform/fault"
)

var ErrPromotionUnverified = errors.New("source plan does not have matching deployment evidence on every target")

func runtimePackage(s PlanSnapshot) bool {
	if s.Runtime == nil || s.Runtime.Deployment == nil {
		return false
	}
	d := s.Runtime.Deployment
	return d.Systemd != nil && d.Systemd.EnvironmentOnly || d.WindowsService != nil && d.WindowsService.RuntimeConsumerUnit != ""
}

// Verify the evidence at draft creation. The destination captures its own
// configuration, target set and approval policy through the regular plan path.
func (s *Service) promotionEvidence(ctx context.Context, actor, sourceID string, dest PlanSnapshot, authorize func(context.Context, string) error) ([]string, error) {
	if !ValidID(sourceID) || dest.Environment.Tier != "production" || runtimePackage(dest) {
		return nil, fault.Invalid
	}
	source, err := s.ReleasePlan(ctx, actor, dest.ProjectID, sourceID)
	if err != nil {
		return nil, err
	}
	snap := source.Snapshot
	if err = s.AuthorizeEnvironment(ctx, actor, dest.ProjectID, snap.Environment.ID, "deploy"); err != nil {
		return nil, err
	}
	expected := make(map[string]bool, len(snap.Targets))
	for _, t := range snap.Targets {
		if err = authorize(ctx, t.AssetID); err != nil {
			return nil, err
		}
		expected[t.AssetID] = true
	}
	if source.ConfigurationChanged || len(expected) == 0 || len(expected) != len(snap.Targets) ||
		(snap.Environment.Tier != "test" && snap.Environment.Tier != "staging") || snap.Environment.ID == dest.Environment.ID ||
		snap.ReleaseVersionID != dest.ReleaseVersionID || snap.ManifestSHA256 != dest.ManifestSHA256 ||
		snap.Artifact != dest.Artifact || snap.Unit.Mode != dest.Unit.Mode || runtimePackage(snap) {
		return nil, ErrPromotionUnverified
	}

	// Only code-selected table names and expressions are interpolated below.
	// Successful Windows environment-preparation receipts have no installed service.
	var runs, instances, artifact string
	switch snap.Unit.Mode {
	case "files", "docker-compose", "iis-static", "iis-aspnet", "iis-proxy":
		runs, instances, artifact = "release_file_runs", "release_file_instances", "r.request->>'artifactSha256'"
	case "systemd":
		runs, instances, artifact = "release_service_runs", "release_service_instances", "r.receipt->>'currentArtifactSha256'"
	case "windows-service":
		runs, instances, artifact = "release_windows_runs", "release_service_instances", "r.receipt->'current'->>'artifactSha256'"
	default:
		return nil, fault.Invalid
	}
	rows, err := s.db.Rows(ctx, `SELECT r.id, r.asset_id FROM `+runs+` r
		JOIN `+instances+` i USING (project_id,unit_id,asset_id)
		WHERE r.project_id=$1 AND r.unit_id=$2 AND r.plan_id=$3 AND r.state='succeeded'
		AND r.receipt->>'state'='succeeded' AND r.receipt->>'revision'=i.revision::text
		AND r.receipt->'binding'->>'runnerId'=i.runner_id::text
		AND r.receipt->'binding'->>'planSha256'=$4 AND `+artifact+`=$5
		AND NOT i.quarantined AND NOT EXISTS (SELECT 1 FROM release_asset_reservations a WHERE a.asset_id=r.asset_id)
		ORDER BY r.asset_id`, dest.ProjectID, source.UnitID, source.ID, source.SnapshotSHA256, dest.Artifact.SHA256)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	evidence := make([]string, 0, len(expected))
	for rows.Next() {
		var runID, assetID string
		if err := rows.Scan(&runID, &assetID); err != nil {
			return nil, err
		}
		if !expected[assetID] {
			return nil, ErrPromotionUnverified
		}
		delete(expected, assetID)
		evidence = append(evidence, runID)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if len(expected) != 0 {
		return nil, ErrPromotionUnverified
	}
	return evidence, nil
}
