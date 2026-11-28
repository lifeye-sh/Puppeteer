package projectrelease

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
)

type PlanScheduleInput struct {
	Name           string    `json:"name"`
	UnitID         string    `json:"unitId"`
	SourcePlanID   string    `json:"sourcePlanId"`
	ScheduledAt    time.Time `json:"scheduledAt"`
	IdempotencyKey string    `json:"idempotencyKey"`
}
type PlanSchedule struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	UnitID        string     `json:"unitId"`
	SourcePlanID  string     `json:"sourcePlanId"`
	ScheduledAt   time.Time  `json:"scheduledAt"`
	ExpiresAt     time.Time  `json:"expiresAt"`
	State         string     `json:"state"`
	Reason        string     `json:"reason"`
	PlanID        string     `json:"planId"`
	Version       int64      `json:"version"`
	CreatedAt     time.Time  `json:"createdAt"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
	ProjectID     string     `json:"-"`
	ActorID       string     `json:"-"`
	SourceIP      string     `json:"-"`
	targetSHA256  string
	requestSHA256 string
}
type PlanSchedules struct {
	Items     []PlanSchedule `json:"items"`
	CanManage bool           `json:"canManage"`
}

const scheduleColumns = `id,project_id,actor_id,host(source_ip),request_sha256,target_sha256,name,coalesce(unit_id::text,''),coalesce(source_plan_id::text,''),scheduled_at,expires_at,state,reason,coalesce(plan_id::text,''),version,created_at,finished_at`

func scanSchedule(row scanner) (out PlanSchedule, err error) {
	err = row.Scan(&out.ID, &out.ProjectID, &out.ActorID, &out.SourceIP, &out.requestSHA256, &out.targetSHA256, &out.Name, &out.UnitID, &out.SourcePlanID, &out.ScheduledAt, &out.ExpiresAt, &out.State, &out.Reason, &out.PlanID, &out.Version, &out.CreatedAt, &out.FinishedAt)
	out.ScheduledAt = out.ScheduledAt.UTC()
	out.ExpiresAt = out.ExpiresAt.UTC()
	return
}
func (s *Service) PlanSchedules(ctx context.Context, actor, project string) (PlanSchedules, error) {
	out := PlanSchedules{Items: []PlanSchedule{}}
	p, err := s.access(ctx, actor, project, false)
	if err != nil {
		return out, err
	}
	if p.AccessRole != "owner" {
		return out, fault.Denied
	}
	out.CanManage = true
	rows, err := s.db.Rows(ctx, `SELECT `+scheduleColumns+` FROM release_plan_schedules WHERE project_id=$1 ORDER BY (state='pending') DESC,CASE WHEN state='pending' THEN scheduled_at END,created_at DESC,id LIMIT 100`, project)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanSchedule(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

// Repeating a registration returns its current state. The original resolved IP
// and snapshots remain fixed even if a management client retries elsewhere.
func (s *Service) CreatePlanSchedule(ctx context.Context, actor, project, ip string, in PlanScheduleInput, authorize func(context.Context, string) error) (PlanSchedule, bool, error) {
	var empty PlanSchedule
	if err := s.secretOwner(ctx, actor, project); err != nil {
		return empty, false, err
	}
	in.Name = strings.TrimSpace(in.Name)
	in.UnitID = strings.ToLower(in.UnitID)
	in.SourcePlanID = strings.ToLower(in.SourcePlanID)
	in.IdempotencyKey = strings.ToLower(in.IdempotencyKey)
	in.ScheduledAt = in.ScheduledAt.UTC().Truncate(time.Microsecond)
	if !validPromotionName(in.Name) ||
		!ValidID(in.UnitID) || !ValidID(in.SourcePlanID) || !ValidID(in.IdempotencyKey) || in.ScheduledAt.IsZero() {
		return empty, false, fault.Invalid
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Zone() != "" {
		return empty, false, fault.Invalid
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return empty, false, fault.Invalid
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	existing, err := scanSchedule(s.db.Row(ctx, "SELECT "+scheduleColumns+" FROM release_plan_schedules WHERE project_id=$1 AND idempotency_key=$2", project, in.IdempotencyKey))
	if err == nil {
		if existing.requestSHA256 != hash || existing.ActorID != actor {
			return empty, false, fault.Conflict
		}
		return existing, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return empty, false, err
	}
	var count int
	var future bool
	if err = s.db.Row(ctx, `SELECT count(*),$2::timestamptz>clock_timestamp() FROM release_plan_schedules WHERE project_id=$1 AND state='pending'`, project, in.ScheduledAt).Scan(&count, &future); err != nil {
		return empty, false, err
	}
	if !future {
		return empty, false, fault.Invalid
	}
	if count >= 32 {
		return empty, false, fault.Conflict
	}
	target, err := s.promotionTarget(ctx, actor, project, in.UnitID, in.SourcePlanID, authorize)
	if err != nil {
		return empty, false, err
	}
	_, digest, err := snapshotDigest(target)
	if err != nil {
		return empty, false, err
	}
	out, err := scanSchedule(s.db.Row(ctx, `INSERT INTO release_plan_schedules(project_id,actor_id,source_ip,idempotency_key,request_sha256,name,unit_id,source_plan_id,target_sha256,scheduled_at,expires_at)
	SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10::timestamptz,$10::timestamptz+interval '10 minutes' WHERE $10::timestamptz>clock_timestamp() RETURNING `+scheduleColumns, project, actor, addr.Unmap().String(), in.IdempotencyKey, hash, in.Name, in.UnitID, in.SourcePlanID, digest, in.ScheduledAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, false, fault.Invalid
	}
	return out, false, err
}
func (s *Service) CancelPlanSchedule(ctx context.Context, actor, project, id string, version int64) (PlanSchedule, error) {
	var empty PlanSchedule
	p, err := s.access(ctx, actor, project, true)
	if err != nil {
		return empty, err
	}
	if p.AccessRole != "owner" {
		return empty, fault.Denied
	}
	if !ValidID(id) || version < 1 {
		return empty, fault.Invalid
	}
	item, err := scanSchedule(s.db.Row(ctx, `UPDATE release_plan_schedules SET state='canceled',reason='operator_canceled',version=version+1,finished_at=clock_timestamp()
	WHERE project_id=$1 AND id=$2 AND version=$3 AND state='pending' RETURNING `+scheduleColumns, project, id, version))
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Conflict
	}
	return item, err
}
func (s *Service) QuarantinePlanSchedules(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `UPDATE release_plan_schedules SET state='canceled',reason='restored',version=version+1,finished_at=clock_timestamp() WHERE state='pending'`)
	return err
}

const PlanSchedulePageSize = 16

type PlanScheduleKey struct {
	ProjectID, ID string
	ScheduledAt   time.Time
}

func (s *Service) DuePlanSchedules(ctx context.Context, after PlanScheduleKey) ([]PlanScheduleKey, error) {
	if after.ID == "" {
		after.ID = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := s.db.Rows(ctx, `SELECT project_id,id,scheduled_at FROM release_plan_schedules WHERE state='pending' AND scheduled_at<=statement_timestamp()
		AND (scheduled_at,id)>($1,$2) ORDER BY scheduled_at,id LIMIT $3`, after.ScheduledAt, after.ID, PlanSchedulePageSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlanScheduleKey
	for rows.Next() {
		var key PlanScheduleKey
		if err = rows.Scan(&key.ProjectID, &key.ID, &key.ScheduledAt); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

type DuePlanSchedule struct {
	PlanSchedule
	Expired     bool
	OwnerActive bool
}

// Project first, then the schedule, matching management and plan writers.
// Busy, canceled or already processed rows are skipped by this worker.
func (s *Service) LockDuePlanSchedule(ctx context.Context, key PlanScheduleKey) (*DuePlanSchedule, error) {
	if !s.db.InTransaction(ctx) {
		return nil, fault.Invalid
	}
	var owner string
	var archived bool
	err := s.db.Row(ctx, "SELECT owner_id,archived FROM release_projects WHERE id=$1 FOR UPDATE SKIP LOCKED", key.ProjectID).Scan(&owner, &archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item, err := scanSchedule(s.db.Row(ctx, "SELECT "+scheduleColumns+" FROM release_plan_schedules WHERE project_id=$1 AND id=$2 AND state='pending' AND scheduled_at<=clock_timestamp() FOR UPDATE SKIP LOCKED", key.ProjectID, key.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := DuePlanSchedule{PlanSchedule: item, OwnerActive: !archived && owner == item.ActorID}
	err = s.db.Row(ctx, "SELECT clock_timestamp()>=$1::timestamptz", item.ExpiresAt).Scan(&out.Expired)
	return &out, err
}

var ErrScheduleConfigurationChanged = errors.New("scheduled destination changed")
var ErrScheduleExpired = errors.New("scheduled promotion window expired")

func (s *Service) ScheduledPromotionDraft(ctx context.Context, item *DuePlanSchedule, authorize func(context.Context, string) error) (ReleasePlanDetail, error) {
	var empty ReleasePlanDetail
	dest, err := s.promotionTarget(ctx, item.ActorID, item.ProjectID, item.UnitID, item.SourcePlanID, authorize)
	if err != nil {
		return empty, err
	}
	_, digest, err := snapshotDigest(dest)
	if err != nil {
		return empty, err
	}
	if digest != item.targetSHA256 {
		return empty, ErrScheduleConfigurationChanged
	}
	in := ReleasePlanInput{Name: "scheduled-" + item.ID, UnitID: item.UnitID, PromotionSourcePlanID: item.SourcePlanID, ReleaseVersionID: dest.ReleaseVersionID, ManifestSHA256: dest.ManifestSHA256,
		UnitVersion: dest.Unit.Version, ComponentVersion: dest.Component.Version, EnvironmentVersion: dest.Environment.Version}
	plan, err := s.CreateReleasePlan(ctx, item.ActorID, item.ProjectID, in, authorize)
	if err == nil && plan.SnapshotSHA256 != item.targetSHA256 {
		return empty, ErrScheduleConfigurationChanged
	}
	return plan, err
}

func (s *Service) FinishPlanSchedule(ctx context.Context, item *DuePlanSchedule, state, reason, planID string) error {
	// No draft may survive an attempt crossing the end of its window.
	tag, err := s.db.Exec(ctx, `UPDATE release_plan_schedules SET state=$3,reason=$4,plan_id=NULLIF($5,'')::uuid,finished_at=clock_timestamp(),version=version+1
		WHERE project_id=$1 AND id=$2 AND state='pending' AND ($3='missed' OR clock_timestamp()<expires_at)`, item.ProjectID, item.ID, state, reason, planID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrScheduleExpired
	}
	return err
}
