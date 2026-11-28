package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
)

type RolloutStep struct {
	PlanID    string   `json:"planId"`
	DependsOn []string `json:"dependsOn"`
}
type RolloutInput struct {
	Name           string        `json:"name"`
	IdempotencyKey string        `json:"idempotencyKey"`
	Steps          []RolloutStep `json:"steps"`
	BatchSize      int           `json:"batchSize"`
	FailureLimit   int           `json:"failureLimit"`
	MinAvailable   int           `json:"minAvailable"`
	TrafficMode    string        `json:"trafficMode"`
}
type Rollout struct {
	ID            string        `json:"id"`
	Name          string        `json:"name"`
	EnvironmentID string        `json:"environmentId"`
	BatchSize     int           `json:"batchSize"`
	FailureLimit  int           `json:"failureLimit"`
	MinAvailable  int           `json:"minAvailable"`
	TrafficMode   string        `json:"trafficMode"`
	Steps         []RolloutStep `json:"steps"`
	Batch         int           `json:"batch"`
	Version       int64         `json:"version"`
	State         string        `json:"state"`
	Reason        string        `json:"reason"`
	GateUntil     *time.Time    `json:"gateUntil,omitempty"`
}
type RolloutTarget struct {
	PlanID   string `json:"planId"`
	UnitID   string `json:"unitId"`
	AssetID  string `json:"assetId"`
	Batch    int    `json:"batch"`
	RunID    string `json:"runId,omitempty"`
	State    string `json:"state"`
	Verified bool   `json:"verified"`
}
type RolloutEvent struct {
	Action    string          `json:"action"`
	Batch     int             `json:"batch"`
	CreatedAt time.Time       `json:"createdAt"`
	Details   json.RawMessage `json:"details"`
}
type RolloutDetail struct {
	Rollout
	Targets []RolloutTarget `json:"targets"`
	Events  []RolloutEvent  `json:"events"`
}
type RolloutAction struct {
	Version int64  `json:"version"`
	Healthy *int   `json:"healthy,omitempty"`
	Serving bool   `json:"serving,omitempty"`
	Drained bool   `json:"drained,omitempty"`
	Note    string `json:"note,omitempty"`
}

var ErrRolloutGate = errors.New("rollout gate is closed")
var ErrRolloutReceipt = errors.New("rollout requires current deployment receipts")
var ErrRolloutCapacity = errors.New("insufficient rollout capacity or drain evidence")

// Preserve the submitted order among simultaneously eligible steps.
func orderRollout(steps []RolloutStep) ([]string, error) {
	if len(steps) < 1 || len(steps) > 32 {
		return nil, fault.Invalid
	}
	all := map[string]bool{}
	for _, step := range steps {
		if !ValidID(step.PlanID) || all[step.PlanID] {
			return nil, fault.Invalid
		}
		all[step.PlanID] = true
	}
	for _, step := range steps {
		seen := map[string]bool{}
		for _, parent := range step.DependsOn {
			if !all[parent] || seen[parent] || parent == step.PlanID {
				return nil, fault.Invalid
			}
			seen[parent] = true
		}
	}
	ordered := make([]string, 0, len(steps))
	done := map[string]bool{}
	for len(ordered) < len(steps) {
		before := len(ordered)
		for _, step := range steps {
			if done[step.PlanID] {
				continue
			}
			ready := true
			for _, parent := range step.DependsOn {
				if !done[parent] {
					ready = false
					break
				}
			}
			if ready {
				ordered = append(ordered, step.PlanID)
				done[step.PlanID] = true
			}
		}
		if len(ordered) == before {
			return nil, fault.Invalid
		}
	}
	return ordered, nil
}

const rolloutColumns = `id,name,environment_id,batch_size,failure_limit,min_available,traffic_mode,dependencies,batch,version,state,reason,gate_until`

func scanRollout(row scanner) (Rollout, error) {
	var r Rollout
	var raw []byte
	err := row.Scan(&r.ID, &r.Name, &r.EnvironmentID, &r.BatchSize, &r.FailureLimit, &r.MinAvailable, &r.TrafficMode, &raw, &r.Batch, &r.Version, &r.State, &r.Reason, &r.GateUntil)
	if err == nil {
		err = json.Unmarshal(raw, &r.Steps)
	}
	return r, err
}
func (s *Service) Rollouts(ctx context.Context, actor, project string) ([]Rollout, error) {
	if _, err := s.access(ctx, actor, project, false); err != nil {
		return nil, err
	}
	rows, err := s.db.Rows(ctx, `SELECT `+rolloutColumns+` FROM release_rollouts WHERE project_id=$1 ORDER BY (state IN ('active','waiting','paused')) DESC,created_at DESC,id LIMIT 256`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rollout{}
	for rows.Next() {
		r, err := scanRollout(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type RolloutAuthorize func(context.Context, string) error

func (s *Service) rolloutTargets(ctx context.Context, project, id string) ([]RolloutTarget, error) {
	rows, err := s.db.Rows(ctx, `SELECT t.plan_id,t.unit_id,t.asset_id,t.batch,COALESCE(t.run_id::text,''),CASE WHEN t.run_id IS NULL THEN 'pending' ELSE COALESCE(e.state,'unknown') END,
        COALESCE(e.installed AND (e.reservation IS NULL OR EXISTS(SELECT 1 FROM release_rollout_targets sibling WHERE sibling.rollout_id=t.rollout_id AND sibling.reserved AND sibling.batch>t.batch AND sibling.run_id=e.reservation)),false)
        FROM release_rollout_targets t LEFT JOIN release_rollout_run_evidence e ON (e.id,e.plan_id,e.asset_id)=(t.run_id,t.plan_id,t.asset_id)
        WHERE t.project_id=$1 AND t.rollout_id=$2 ORDER BY t.batch,t.asset_id`, project, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RolloutTarget{}
	for rows.Next() {
		var t RolloutTarget
		if err = rows.Scan(&t.PlanID, &t.UnitID, &t.AssetID, &t.Batch, &t.RunID, &t.State, &t.Verified); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
func (s *Service) RolloutDetail(ctx context.Context, actor, project, id string, auth RolloutAuthorize) (RolloutDetail, error) {
	var out RolloutDetail
	if !ValidID(id) || auth == nil {
		return out, fault.Invalid
	}
	if _, err := s.access(ctx, actor, project, false); err != nil {
		return out, err
	}
	var err error
	out.Rollout, err = scanRollout(s.db.Row(ctx, `SELECT `+rolloutColumns+` FROM release_rollouts WHERE project_id=$1 AND id=$2`, project, id))
	if err != nil {
		return out, err
	}
	out.Targets, err = s.rolloutTargets(ctx, project, id)
	if err != nil {
		return out, err
	}
	for _, target := range out.Targets {
		if err = auth(ctx, target.AssetID); err != nil {
			return RolloutDetail{}, err
		}
	}
	rows, err := s.db.Rows(ctx, `SELECT action,batch,details,created_at FROM release_rollout_events WHERE rollout_id=$1 ORDER BY id DESC LIMIT 100`, id)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Events = []RolloutEvent{}
	for rows.Next() {
		var event RolloutEvent
		if err = rows.Scan(&event.Action, &event.Batch, &event.Details, &event.CreatedAt); err != nil {
			return out, err
		}
		out.Events = append(out.Events, event)
	}
	return out, rows.Err()
}
func (s *Service) rolloutEvent(ctx context.Context, id, actor, action string, batch int, details any) error {
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO release_rollout_events(rollout_id,actor_id,action,batch,details) VALUES($1,$2,$3,$4,$5)`, id, actor, action, batch, raw)
	return err
}

func (s *Service) CreateRollout(ctx context.Context, actor, project string, in RolloutInput, auth RolloutAuthorize) (RolloutDetail, error) {
	var out RolloutDetail
	in.Name = strings.TrimSpace(in.Name)
	if auth == nil || !ValidID(in.IdempotencyKey) || in.Name == "" || utf8.RuneCountInString(in.Name) > 64 || in.BatchSize < 1 || in.BatchSize > 64 || in.FailureLimit < 0 || in.FailureLimit >= in.BatchSize || in.MinAvailable < 0 || in.MinAvailable > 255 || (in.TrafficMode != "external-drain" && in.TrafficMode != "downtime") {
		return out, fault.Invalid
	}
	order, err := orderRollout(in.Steps)
	if err != nil {
		return out, err
	}
	if _, err = s.access(ctx, actor, project, true); err != nil {
		return out, err
	}
	raw, _ := json.Marshal(in)
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	var id, oldDigest string
	err = s.db.Row(ctx, `SELECT id,request_sha256 FROM release_rollouts WHERE project_id=$1 AND actor_id=$2 AND request_key=$3`, project, actor, in.IdempotencyKey).Scan(&id, &oldDigest)
	if err == nil {
		if oldDigest != digest {
			return out, fault.Conflict
		}
		return s.RolloutDetail(ctx, actor, project, id, auth)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	var count int
	if err = s.db.Row(ctx, `SELECT count(*) FROM release_rollouts WHERE project_id=$1 AND state IN ('waiting','active','paused')`, project).Scan(&count); err != nil {
		return out, err
	}
	if count >= 256 {
		return out, fault.Conflict
	}
	batch := 1
	targets := []RolloutTarget{}
	seenUnits := map[string]bool{}
	env, version := "", ""
	for _, planID := range order {
		p, err := s.ReleasePlan(ctx, actor, project, planID)
		if err != nil {
			return out, err
		}
		snap := p.Snapshot
		if env == "" {
			env = snap.Environment.ID
			version = p.ReleaseVersionID
			if err = s.AuthorizeEnvironment(ctx, actor, project, env, "deploy"); err != nil {
				return out, err
			}
		}
		if p.ConfigurationChanged || snap.Environment.ID != env || p.ReleaseVersionID != version || seenUnits[p.UnitID] || snap.Runtime == nil || snap.Runtime.Deployment == nil || runtimePackage(snap) || len(snap.Targets) == 0 {
			return out, fault.Conflict
		}
		if !rolloutRuntimeSupported(snap.Unit) {
			return out, fault.Invalid
		}
		if len(snap.Targets)-min(in.BatchSize, len(snap.Targets)) < in.MinAvailable {
			return out, ErrRolloutCapacity
		}
		seenUnits[p.UnitID] = true
		for i, t := range snap.Targets {
			if err = auth(ctx, t.AssetID); err != nil {
				return out, err
			}
			if i > 0 && i%in.BatchSize == 0 {
				batch++
			}
			targets = append(targets, RolloutTarget{PlanID: p.ID, UnitID: p.UnitID, AssetID: t.AssetID, Batch: batch})
		}
		batch++
	}
	if len(targets) > 256 {
		return out, fault.Invalid
	}
	steps, _ := json.Marshal(in.Steps)
	err = s.db.Row(ctx, `INSERT INTO release_rollouts(project_id,actor_id,request_key,request_sha256,name,environment_id,batch_size,failure_limit,min_available,traffic_mode,dependencies) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`, project, actor, in.IdempotencyKey, digest, in.Name, env, in.BatchSize, in.FailureLimit, in.MinAvailable, in.TrafficMode, steps).Scan(&id)
	if err != nil {
		return out, err
	}
	for _, t := range targets {
		var busy bool
		err = s.db.Row(ctx, `SELECT EXISTS(SELECT 1 FROM release_rollout_run_evidence WHERE project_id=$1 AND unit_id=$2 AND asset_id=$3 AND state IN ('queued','running','unknown')) OR EXISTS(SELECT 1 FROM release_asset_reservations WHERE asset_id=$3)`, project, t.UnitID, t.AssetID).Scan(&busy)
		if err != nil {
			return out, err
		}
		if busy {
			return out, fault.Conflict
		}
		tag, err := s.db.Exec(ctx, `INSERT INTO release_rollout_targets(rollout_id,project_id,plan_id,unit_id,asset_id,batch) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, id, project, t.PlanID, t.UnitID, t.AssetID, t.Batch)
		if err != nil {
			return out, err
		}
		if tag.RowsAffected() != 1 {
			return out, fault.Conflict
		}
	}
	if err = s.rolloutEvent(ctx, id, actor, "created", 1, map[string]int{"targets": len(targets)}); err != nil {
		return out, err
	}
	return s.RolloutDetail(ctx, actor, project, id, auth)
}

// Mirror the available concrete file and service run paths for each target OS.
func rolloutRuntimeSupported(unit Unit) bool {
	if unit.TargetOS == "windows" {
		return unit.Mode == "windows-service" || iisMode(unit.Mode)
	}
	return unit.TargetOS == "linux" && (unit.Mode == "files" || unit.Mode == "docker-compose" || unit.Mode == "systemd")
}
