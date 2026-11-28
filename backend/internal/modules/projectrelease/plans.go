package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projectkube"
	"puppeteer/backend/internal/platform/wincontainer"
	"sort"
	"strings"
	"time"
)

const MaxReleasePlans = 100

type ReleasePlanInput struct {
	PromotionSourcePlanID string `json:"promotionSourcePlanId,omitempty"`
	Name                  string `json:"name"`
	UnitID                string `json:"unitId"`
	ReleaseVersionID      string `json:"releaseVersionId"`
	ManifestSHA256        string `json:"manifestSha256"`
	UnitVersion           int64  `json:"unitVersion"`
	ComponentVersion      int64  `json:"componentVersion"`
	EnvironmentVersion    int64  `json:"environmentVersion"`
}
type PlanTarget struct {
	BindingID string `json:"bindingId"`
	AssetID   string `json:"assetId,omitempty"`
}

// No credential, ciphertext or decrypted project secret is captured. Asset
// identities are internal until the application reauthorizes/redacts each one.
type PlanSnapshot struct {
	Version          int                   `json:"version"`
	ProjectID        string                `json:"projectId"`
	ReleaseVersionID string                `json:"releaseVersionId"`
	ManifestSHA256   string                `json:"manifestSha256"`
	Unit             Unit                  `json:"unit"`
	Component        Component             `json:"component"`
	Environment      Environment           `json:"environment"`
	Runtime          *RuntimeConfig        `json:"runtime"`
	Variables        []EnvironmentVariable `json:"variables"`
	Artifact         VersionManifestItem   `json:"artifact"`
	Targets          []PlanTarget          `json:"targets"`
}
type ReleasePlan struct {
	RolloutEligible       bool      `json:"rolloutEligible"`
	PromotionSourcePlanID string    `json:"promotionSourcePlanId,omitempty"`
	ID                    string    `json:"id"`
	Name                  string    `json:"name"`
	UnitID                string    `json:"unitId"`
	ReleaseVersionID      string    `json:"releaseVersionId"`
	Status                string    `json:"status"`
	SnapshotSHA256        string    `json:"snapshotSha256"`
	CreatedAt             time.Time `json:"createdAt"`
	TargetCount           int       `json:"targetCount"`
}
type ReleasePlans struct {
	Items    []ReleasePlan `json:"items"`
	CanEdit  bool          `json:"canEdit"`
	MaxCount int           `json:"maxCount"`
}
type ReleasePlanDetail struct {
	ReleasePlan
	Snapshot             PlanSnapshot `json:"snapshot"`
	ConfigurationChanged bool         `json:"configurationChanged"`
	CanEdit              bool         `json:"canEdit"`
	Ready                bool         `json:"ready"`
}

const planColumns = `p.id,COALESCE(p.promotion_source_plan_id::text,''),p.name,p.unit_id,p.release_version_id,p.status,p.snapshot_sha256,p.created_at,(SELECT count(*) FROM release_plan_targets WHERE plan_id=p.id),
	COALESCE(p.snapshot#>>'{unit,targetOS}',''),COALESCE(p.snapshot#>>'{unit,mode}',''),
	COALESCE(jsonb_typeof(p.snapshot#>'{runtime,deployment}')='object',false)
	AND COALESCE(p.snapshot#>>'{runtime,deployment,systemd,environmentOnly}','false')<>'true'
	AND COALESCE(p.snapshot#>>'{runtime,deployment,windowsService,runtimeConsumerUnit}','')=''`

func scanPlan(row scanner) (ReleasePlan, error) {
	var p ReleasePlan
	var unit Unit
	var deployable bool
	err := row.Scan(&p.ID, &p.PromotionSourcePlanID, &p.Name, &p.UnitID, &p.ReleaseVersionID, &p.Status, &p.SnapshotSHA256, &p.CreatedAt, &p.TargetCount, &unit.TargetOS, &unit.Mode, &deployable)
	p.RolloutEligible = err == nil && deployable && p.TargetCount > 0 && rolloutRuntimeSupported(unit)
	return p, err
}
func snapshotDigest(snapshot PlanSnapshot) ([]byte, string, error) {
	raw, err := json.Marshal(snapshot)
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), err
}
func (s *Service) capturePlan(ctx context.Context, actor, projectID, unitID, versionID, digest string, artifact VersionManifestItem) (PlanSnapshot, error) {
	out := PlanSnapshot{Version: 1, ProjectID: strings.ToLower(projectID), ReleaseVersionID: strings.ToLower(versionID), ManifestSHA256: digest, Artifact: artifact, Targets: []PlanTarget{}}
	runtime, err := s.Runtime(ctx, actor, projectID, unitID)
	if err != nil {
		return out, err
	}
	out.Unit = runtime.Unit
	out.Runtime = runtime.Config
	out.Component, err = s.component(ctx, projectID, out.Unit.ComponentID)
	if err != nil {
		return out, err
	}
	out.Environment, err = s.environment(ctx, projectID, out.Unit.EnvironmentID)
	if err != nil {
		return out, err
	}
	variables, err := s.Variables(ctx, actor, projectID, out.Unit.EnvironmentID)
	if err != nil {
		return out, err
	}
	out.Variables = variables.Items
	sort.Slice(out.Variables, func(i, j int) bool { return out.Variables[i].Name < out.Variables[j].Name })
	targets, err := s.TargetState(ctx, actor, projectID, unitID)
	if err != nil {
		return out, err
	}
	for _, t := range targets.Targets {
		out.Targets = append(out.Targets, PlanTarget{BindingID: t.ID, AssetID: t.AssetID})
	}
	sort.Slice(out.Targets, func(i, j int) bool { return out.Targets[i].AssetID < out.Targets[j].AssetID })
	// PostgreSQL JSONB normalizes object key order; typed encoding is the digest
	// contract. Normalize timestamps to UTC for restore/session timezone stability.
	out.Unit.UpdatedAt = out.Unit.UpdatedAt.UTC()
	out.Component.UpdatedAt = out.Component.UpdatedAt.UTC()
	out.Environment.UpdatedAt = out.Environment.UpdatedAt.UTC()
	return out, nil
}
func (s *Service) ReleasePlans(ctx context.Context, actor, projectID string) (ReleasePlans, error) {
	out := ReleasePlans{Items: []ReleasePlan{}, MaxCount: MaxReleasePlans}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	out.CanEdit = !p.Archived && p.AccessRole != "viewer"
	rows, err := s.db.Rows(ctx, `SELECT `+planColumns+` FROM release_plans p WHERE p.project_id=$1 ORDER BY p.created_at DESC,p.id`, projectID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		v, e := scanPlan(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, v)
	}
	return out, rows.Err()
}

// Application must redact Snapshot.Targets before serializing this result.
func (s *Service) ReleasePlan(ctx context.Context, actor, projectID, id string) (ReleasePlanDetail, error) {
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return ReleasePlanDetail{}, err
	}
	return s.releasePlanForProject(ctx, actor, projectID, id, p)
}

// OperatingPlan keeps authorization and plan reads under the same project lock.
// Writers take the exclusive lock before reading the snapshot; readers can
// share the project lock with other plan and archive views.
func (s *Service) OperatingPlan(ctx context.Context, actor, projectID, id string, write bool) (ReleasePlanDetail, error) {
	p, err := s.access(ctx, actor, projectID, write)
	if err != nil {
		return ReleasePlanDetail{}, err
	}
	plan, err := s.releasePlanForProject(ctx, actor, projectID, id, p)
	if err != nil {
		return plan, err
	}
	return plan, s.authorizeProjectEnvironment(ctx, actor, p, plan.Snapshot.Unit.EnvironmentID, "operate")
}

func (s *Service) releasePlanForProject(ctx context.Context, actor, projectID, id string, p Project) (ReleasePlanDetail, error) {
	var out ReleasePlanDetail
	var err error
	if !ValidID(id) {
		return out, fault.Invalid
	}
	out.CanEdit = !p.Archived && p.AccessRole != "viewer"
	out.ReleasePlan, err = scanPlan(s.db.Row(ctx, `SELECT `+planColumns+` FROM release_plans p WHERE p.project_id=$1 AND p.id=$2`, projectID, id))
	if err != nil {
		return out, err
	}
	var raw []byte
	if err = s.db.Row(ctx, `SELECT snapshot FROM release_plans WHERE project_id=$1 AND id=$2`, projectID, id).Scan(&raw); err != nil {
		return out, err
	}
	if err = json.Unmarshal(raw, &out.Snapshot); err != nil {
		return out, err
	}
	_, digest, err := snapshotDigest(out.Snapshot)
	if err != nil {
		return out, err
	}
	if out.Snapshot.Version != 1 || digest != out.SnapshotSHA256 || out.Snapshot.ProjectID != strings.ToLower(projectID) || out.Snapshot.Unit.ID != out.UnitID || out.Snapshot.ReleaseVersionID != out.ReleaseVersionID {
		return out, fault.Conflict
	}
	current, err := s.capturePlan(ctx, actor, projectID, out.UnitID, out.ReleaseVersionID, out.Snapshot.ManifestSHA256, out.Snapshot.Artifact)
	if err != nil {
		return out, err
	}
	_, currentDigest, err := snapshotDigest(current)
	if err != nil {
		return out, err
	}
	out.ConfigurationChanged = currentDigest != out.SnapshotSHA256
	out.CanEdit = environmentAllowed(p, current.Environment, actor, "configure")
	return out, nil
}
func (s *Service) CreateReleasePlan(ctx context.Context, actor, projectID string, in ReleasePlanInput, authorize func(context.Context, string) error) (ReleasePlanDetail, error) {
	var out ReleasePlanDetail
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return out, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if !artifactVersion.MatchString(in.Name) || !ValidID(in.UnitID) || !ValidID(in.ReleaseVersionID) || !artifactHash.MatchString(in.ManifestSHA256) || in.UnitVersion < 1 || in.ComponentVersion < 1 || in.EnvironmentVersion < 1 || authorize == nil {
		return out, fault.Invalid
	}
	var count int
	if err := s.db.Row(ctx, `SELECT count(*) FROM release_plans WHERE project_id=$1`, projectID).Scan(&count); err != nil {
		return out, err
	}
	if count >= MaxReleasePlans {
		return out, fault.Conflict
	}
	v, err := s.ReleaseVersion(ctx, actor, projectID, in.ReleaseVersionID)
	if err != nil {
		return out, err
	}
	if v.ManifestSHA256 != in.ManifestSHA256 {
		return out, fault.Conflict
	}
	unit, err := scanUnit(s.db.Row(ctx, `SELECT `+unitColumns+` FROM release_units WHERE project_id=$1 AND id=$2`, projectID, in.UnitID))
	if err != nil {
		return out, err
	}
	var selected *Artifact
	if err = s.AuthorizeEnvironment(ctx, actor, projectID, unit.EnvironmentID, "configure"); err != nil {
		return out, err
	}
	for i := range v.Artifacts {
		a := &v.Artifacts[i]
		if a.ComponentID == unit.ComponentID && a.TargetOS == unit.TargetOS && a.TargetArch == unit.TargetArch && a.ID == unit.ArtifactID {
			selected = a
			break
		}
	}
	if selected == nil {
		return out, fault.Invalid
	}
	snapshot, err := s.capturePlan(ctx, actor, projectID, in.UnitID, v.ID, v.ManifestSHA256, manifestItem(*selected))
	if err != nil {
		return out, err
	}
	if snapshot.Unit.Version != in.UnitVersion || snapshot.Component.Version != in.ComponentVersion || snapshot.Environment.Version != in.EnvironmentVersion {
		return out, fault.Conflict
	}
	if len(snapshot.Targets) == 0 || len(snapshot.Targets) > 100 {
		return out, fault.Invalid
	}
	process, health := runtimeModes(unit.Mode)
	if snapshot.Runtime == nil && (process || health) {
		return out, fault.Invalid
	}
	if snapshot.Runtime != nil {
		if err = ValidateRuntime(unit, snapshot.Runtime); err != nil {
			return out, err
		}
	}
	for _, t := range snapshot.Targets {
		if err = authorize(ctx, t.AssetID); err != nil {
			return out, err
		}
	}
	// Reverify the artifact actually used by this single-unit plan. Other entries
	// in the pinned version remain protected but are not deployed by this plan.
	_, data, err := s.ArtifactData(ctx, actor, projectID, selected.ID)
	if err != nil {
		return out, err
	}
	info, err := InspectArtifact(ctx, data)
	if err != nil {
		return out, err
	}
	if unit.Mode == "kubernetes" {
		if len(snapshot.Variables) != 0 || snapshot.Runtime != nil {
			return out, fault.Invalid
		}
		assets := make([]string, 0, len(snapshot.Targets))
		for _, t := range snapshot.Targets {
			assets = append(assets, t.AssetID)
		}
		if _, err = projectkube.ReadManifest(data, assets); err != nil {
			return out, fault.Invalid
		}
	}
	if unit.Mode == "windows-container" {
		if len(snapshot.Variables) != 0 || snapshot.Runtime != nil {
			return out, fault.Invalid
		}
		if _, err = wincontainer.ReadManifest(data, selected.SHA256); err != nil {
			return out, fault.Invalid
		}
	}
	if err = BuildPlatformReport(info, unit.TargetOS, unit.TargetArch).Validate(); err != nil {
		return out, err
	}
	raw, digest, err := snapshotDigest(snapshot)
	if err != nil {
		return out, err
	}
	if len(raw) > 900<<10 {
		return out, fault.Invalid
	}
	var evidence []string
	if in.PromotionSourcePlanID != "" {
		evidence, err = s.promotionEvidence(ctx, actor, in.PromotionSourcePlanID, snapshot, authorize)
		if err != nil {
			return out, err
		}
	}
	var id string
	if err = s.db.Row(ctx, `INSERT INTO release_plans(project_id,unit_id,component_id,environment_id,release_version_id,manifest_sha256,name,snapshot,snapshot_sha256,promotion_source_plan_id,promotion_run_ids) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,NULLIF($10,'')::uuid,COALESCE($11::text[],'{}')::uuid[]) RETURNING id`, projectID, unit.ID, unit.ComponentID, unit.EnvironmentID, v.ID, v.ManifestSHA256, in.Name, raw, digest, in.PromotionSourcePlanID, evidence).Scan(&id); err != nil {
		return out, err
	}
	for _, t := range snapshot.Targets {
		if _, err = s.db.Exec(ctx, `INSERT INTO release_plan_targets(plan_id,project_id,asset_id) VALUES($1,$2,$3)`, id, projectID, t.AssetID); err != nil {
			return out, err
		}
	}
	for _, variable := range snapshot.Variables {
		if variable.SecretID != "" {
			if _, err = s.db.Exec(ctx, `INSERT INTO release_plan_secret_refs(plan_id,project_id,secret_id,secret_version) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`, id, projectID, variable.SecretID, variable.SecretVersion); err != nil {
				return out, err
			}
		}
	}
	if err = s.touchProject(ctx, projectID); err != nil {
		return out, err
	}
	return s.ReleasePlan(ctx, actor, projectID, id)
}
func (s *Service) DeleteReleasePlan(ctx context.Context, actor, projectID, id string) error {
	if err := s.editConfiguration(ctx, actor, projectID); err != nil {
		return err
	}
	if !ValidID(id) {
		return fault.Invalid
	}
	var deleted string
	var environmentID string
	if err := s.db.Row(ctx, `SELECT environment_id FROM release_plans WHERE project_id=$1 AND id=$2`, projectID, id).Scan(&environmentID); err != nil {
		return err
	}
	if err := s.AuthorizeEnvironment(ctx, actor, projectID, environmentID, "configure"); err != nil {
		return err
	}
	if err := s.db.Row(ctx, `DELETE FROM release_plans WHERE project_id=$1 AND id=$2 AND status='draft' RETURNING id`, projectID, id).Scan(&deleted); err != nil {
		return err
	}
	return s.touchProject(ctx, projectID)
}
