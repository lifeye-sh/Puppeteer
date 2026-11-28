package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/projecthostprep"
)

type HostPreparation struct {
	ID                                           string                `json:"id"`
	PlanID                                       string                `json:"planId"`
	AssetID                                      string                `json:"assetId"`
	AgentID                                      string                `json:"-"`
	AssetVersion, BindingVersion, ProjectVersion int64                 `json:"-"`
	SnapshotSHA                                  string                `json:"snapshotSha256"`
	Scope                                        projecthostprep.Scope `json:"scope"`
	Digest                                       string                `json:"digest"`
	Requester                                    string                `json:"-"`
	Reviewer                                     string                `json:"-"`
	State                                        string                `json:"state"`
	Version                                      int64                 `json:"version"`
	ExpiresAt                                    time.Time             `json:"expiresAt"`
	Deadline                                     *time.Time            `json:"deadline,omitempty"`
	Mine                                         bool                  `json:"mine"`
}

const hostColumns = `id,plan_id,asset_id,agent_id,asset_version,binding_version,project_version,snapshot_sha256,scope,digest,requester_id,COALESCE(reviewer_id::text,''),state,version,expires_at,deadline`

func scanHost(row scanner, actor string) (HostPreparation, error) {
	var h HostPreparation
	e := row.Scan(&h.ID, &h.PlanID, &h.AssetID, &h.AgentID, &h.AssetVersion, &h.BindingVersion, &h.ProjectVersion, &h.SnapshotSHA, &h.Scope, &h.Digest, &h.Requester, &h.Reviewer, &h.State, &h.Version, &h.ExpiresAt, &h.Deadline)
	h.Mine = actor == h.Requester
	return h, e
}

type HostTarget struct {
	AgentID                      string
	AssetVersion, BindingVersion int64
	OS, Arch                     string
}

func (h HostPreparation) Matches(t HostTarget) bool {
	return h.AgentID == t.AgentID && h.BindingVersion == t.BindingVersion && h.AssetVersion == t.AssetVersion
}
func (s *Service) HostPlan(ctx context.Context, actor, project, plan, asset, action string, auth ReviewAuthorize) (ReleasePlanDetail, error) {
	if _, e := s.access(ctx, actor, project, true); e != nil {
		return ReleasePlanDetail{}, e
	}
	d, e := s.ReleasePlan(ctx, actor, project, plan)
	if e != nil {
		return d, e
	}
	if !ValidID(asset) || auth == nil {
		return d, fault.Invalid
	}
	found := false
	for _, t := range d.Snapshot.Targets {
		if t.AssetID == asset {
			found = true
			break
		}
	}
	if !found {
		return d, fault.Denied
	}
	if e = s.AuthorizeEnvironment(ctx, actor, project, d.Snapshot.Environment.ID, action); e != nil {
		return d, e
	}
	return d, auth(ctx, actor, asset)
}
func (s *Service) HostList(ctx context.Context, actor, project, plan, asset string, auth ReviewAuthorize) ([]HostPreparation, error) {
	if _, e := s.HostPlan(ctx, actor, project, plan, asset, "prepare", auth); e != nil {
		if _, e = s.HostPlan(ctx, actor, project, plan, asset, "approve", auth); e != nil {
			return nil, e
		}
	}
	rows, e := s.db.Rows(ctx, `SELECT `+hostColumns+` FROM release_host_preparations WHERE project_id=$1 AND plan_id=$2 AND asset_id=$3 ORDER BY created_at DESC,id DESC LIMIT 100`, project, plan, asset)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []HostPreparation{}
	for rows.Next() {
		v, e := scanHost(rows, actor)
		if e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Service) CreateHostPreparation(ctx context.Context, actor, project, plan, asset, key string, scope projecthostprep.Scope, t HostTarget, auth ReviewAuthorize) (HostPreparation, error) {
	var empty HostPreparation
	p, e := s.access(ctx, actor, project, true)
	if e != nil {
		return empty, e
	}
	d, e := s.HostPlan(ctx, actor, project, plan, asset, "prepare", auth)
	if e != nil {
		return empty, e
	}
	if !ValidID(key) || !scope.Valid(t.OS) || scope.ProjectID != project || scope.UnitID != d.UnitID || t.OS != d.Snapshot.Unit.TargetOS || t.Arch != d.Snapshot.Unit.TargetArch || d.ConfigurationChanged {
		return empty, fault.Conflict
	}
	content, _ := json.Marshal([]any{plan, d.SnapshotSHA256, p.Version, asset, t.AgentID, t.AssetVersion, t.BindingVersion, scope})
	sum := sha256.Sum256(content)
	digest := hex.EncodeToString(sum[:])
	prior, e := scanHost(s.db.Row(ctx, `SELECT `+hostColumns+` FROM release_host_preparations WHERE project_id=$1 AND requester_id=$2 AND idempotency_key=$3`, project, actor, key), actor)
	if e == nil {
		if prior.Digest != digest {
			return empty, fault.Conflict
		}
		return prior, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return empty, e
	}
	var count int
	if e = s.db.Row(ctx, `SELECT count(*) FROM release_host_preparations WHERE plan_id=$1 AND asset_id=$2`, plan, asset).Scan(&count); e != nil {
		return empty, e
	}
	if count >= 100 {
		return empty, fault.Conflict
	}
	return scanHost(s.db.Row(ctx, `INSERT INTO release_host_preparations(id,project_id,plan_id,asset_id,agent_id,asset_version,binding_version,project_version,snapshot_sha256,scope,digest,requester_id,idempotency_key,state) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'pending') RETURNING `+hostColumns, uuid.NewString(), project, plan, asset, t.AgentID, t.AssetVersion, t.BindingVersion, p.Version, d.SnapshotSHA256, scope, digest, actor, key), actor)
}
func (s *Service) HostAction(ctx context.Context, actor, project, id, action, digest string, version int64, auth ReviewAuthorize) (HostPreparation, error) {
	var empty HostPreparation
	if !ValidID(id) {
		return empty, fault.Invalid
	}
	p, e := s.access(ctx, actor, project, true)
	if e != nil {
		return empty, e
	}
	h, e := scanHost(s.db.Row(ctx, `SELECT `+hostColumns+` FROM release_host_preparations WHERE project_id=$1 AND id=$2 FOR UPDATE`, project, id), actor)
	if e != nil {
		return empty, e
	}
	right := "prepare"
	if action == "approve" || action == "reject" {
		right = "approve"
	}
	d, e := s.HostPlan(ctx, actor, project, h.PlanID, h.AssetID, right, auth)
	if e != nil {
		return empty, e
	}
	if h.Digest != digest || h.Version != version {
		return empty, fault.Conflict
	}
	live := h.State == "running" || h.State == "waiting_restart" || h.State == "unknown"
	if action == "check" {
		if !live || h.State == "running" && h.Deadline != nil && time.Now().Before(*h.Deadline) {
			return empty, fault.Conflict
		}
		return h, nil
	}
	if action == "cancel" {
		if (h.Requester != actor && p.AccessRole != "owner") || (h.State != "approved" && h.State != "pending") {
			return empty, fault.Denied
		}
	} else {
		if p.Version != h.ProjectVersion || d.ConfigurationChanged || d.SnapshotSHA256 != h.SnapshotSHA || !time.Now().Before(h.ExpiresAt) {
			return empty, fault.Conflict
		}
		if _, e = s.HostPlan(ctx, h.Requester, project, h.PlanID, h.AssetID, "prepare", auth); e != nil {
			return empty, e
		}
	}
	next := ""
	reviewer := h.Reviewer
	switch action {
	case "approve", "reject":
		if h.Requester == actor || h.State != "pending" {
			return empty, fault.Denied
		}
		reviewer = actor
		next = "approved"
		if action == "reject" {
			next = "rejected"
		}
	case "cancel":
		next = "cancelled"
	case "apply", "guard":
		if h.Requester != actor || h.Reviewer == "" || h.Reviewer == actor {
			return empty, fault.Denied
		}
		if _, e = s.HostPlan(ctx, h.Reviewer, project, h.PlanID, h.AssetID, "approve", auth); e != nil {
			return empty, e
		}
		if action == "guard" {
			if h.State != "running" || h.Deadline == nil || !time.Now().Before(*h.Deadline) {
				return empty, fault.Conflict
			}
			return h, nil
		}
		if h.State != "approved" {
			return empty, fault.Conflict
		}
		next = "running"
	default:
		return empty, fault.Invalid
	}
	return scanHost(s.db.Row(ctx, `UPDATE release_host_preparations SET state=$2,reviewer_id=NULLIF($3,'')::uuid,version=version+1,deadline=CASE WHEN $2='running' THEN clock_timestamp()+interval '7 minutes' ELSE deadline END WHERE id=$1 RETURNING `+hostColumns, id, next, reviewer), actor)
}
func (s *Service) RecordHostResult(ctx context.Context, h HostPreparation, state string) (HostPreparation, error) {
	switch state {
	case "ready":
		state = "succeeded"
	case "waiting_restart", "unknown":
	case "source_unavailable":
		state = "failed"
	case "not_received":
		if h.Deadline == nil || time.Now().Before(h.Deadline.Add(15*time.Second)) {
			state = "unknown"
		} else {
			state = "failed"
		}
	default:
		return HostPreparation{}, fault.Invalid
	}
	return scanHost(s.db.Row(ctx, `UPDATE release_host_preparations SET state=$2,version=version+1 WHERE id=$1 AND version=$3 AND state IN ('running','waiting_restart','unknown') RETURNING `+hostColumns, h.ID, state, h.Version), h.Requester)
}
func (s *Service) QuarantineHostPreparations(ctx context.Context) error {
	if !s.db.InTransaction(ctx) {
		return fault.Conflict
	}
	_, e := s.db.Exec(ctx, `UPDATE release_host_preparations SET state=CASE WHEN state IN ('approved','pending') THEN 'cancelled' ELSE 'unknown' END,version=version+1 WHERE state IN ('pending','approved','running','waiting_restart','unknown')`)
	return e
}
