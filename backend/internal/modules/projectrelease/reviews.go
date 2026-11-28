package projectrelease

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxPlanReviews = 100

// Offline restore quarantine invalidates the authorization context while
// preserving historical review decisions and fixed plan snapshots.
func (s *Service) QuarantineReviews(ctx context.Context) error {
	if !s.db.InTransaction(ctx) {
		return fault.Conflict
	}
	_, err := s.db.Exec(ctx, `UPDATE release_projects SET version=version+1,updated_at=now() WHERE id IN (SELECT project_id FROM release_plan_reviews WHERE state IN ('pending','approved'))`)
	return err
}

type ReviewInput struct {
	IdempotencyKey string `json:"idempotencyKey"`
	SnapshotSHA256 string `json:"snapshotSha256"`
	Reason         string `json:"reason"`
}
type ReviewDecision struct {
	Version        int64  `json:"version"`
	SnapshotSHA256 string `json:"snapshotSha256"`
	Decision       string `json:"decision"`
	Note           string `json:"note"`
}
type PlanReview struct {
	ID             string     `json:"id"`
	PlanID         string     `json:"planId"`
	SnapshotSHA256 string     `json:"snapshotSha256"`
	ProjectVersion int64      `json:"projectVersion"`
	RequesterID    string     `json:"requesterId"`
	ReviewerID     string     `json:"reviewerId"`
	Reason         string     `json:"reason"`
	State          string     `json:"state"`
	DecisionNote   string     `json:"decisionNote"`
	Version        int64      `json:"version"`
	CreatedAt      time.Time  `json:"createdAt"`
	ExpiresAt      time.Time  `json:"expiresAt"`
	DecidedAt      *time.Time `json:"decidedAt"`
	Expired        bool       `json:"expired"`
	ContextChanged bool       `json:"contextChanged"`
	CanDecide      bool       `json:"canDecide"`
	CanCancel      bool       `json:"canCancel"`
}
type PlanReviews struct {
	Items           []PlanReview `json:"items"`
	CanRequest      bool         `json:"canRequest"`
	RequireApproval bool         `json:"requireApproval"`
	MaxCount        int          `json:"maxCount"`
}
type ReviewAuthorize func(context.Context, string, string) error

const reviewColumns = `id,plan_id,snapshot_sha256,project_version,requester_id,coalesce(reviewer_id::text,''),reason,state,decision_note,version,created_at,expires_at,decided_at`

func scanReview(row scanner) (PlanReview, error) {
	var r PlanReview
	err := row.Scan(&r.ID, &r.PlanID, &r.SnapshotSHA256, &r.ProjectVersion, &r.RequesterID, &r.ReviewerID, &r.Reason, &r.State, &r.DecisionNote, &r.Version, &r.CreatedAt, &r.ExpiresAt, &r.DecidedAt)
	return r, err
}
func validReviewText(s string, required bool) bool {
	return (!required || strings.TrimSpace(s) != "") && len(s) <= 2000 && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}
func reviewState(r PlanReview, p Project, plan ReleasePlanDetail, actor string, now time.Time) PlanReview {
	r.Expired = !now.Before(r.ExpiresAt)
	r.ContextChanged = r.ProjectVersion != p.Version || plan.ConfigurationChanged || r.SnapshotSHA256 != plan.SnapshotSHA256
	r.CanDecide = r.State == "pending" && !r.Expired && !r.ContextChanged && r.RequesterID != actor && environmentAllowed(p, plan.Snapshot.Environment, actor, "approve")
	r.CanCancel = r.State == "pending" && (r.RequesterID == actor || p.AccessRole == "owner") && !p.Archived
	return r
}
func (s *Service) PlanReviews(ctx context.Context, actor, projectID, planID string) (PlanReviews, error) {
	out := PlanReviews{Items: []PlanReview{}, MaxCount: MaxPlanReviews}
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return out, err
	}
	plan, err := s.ReleasePlan(ctx, actor, projectID, planID)
	if err != nil {
		return out, err
	}
	env, err := s.environment(ctx, projectID, plan.Snapshot.Environment.ID)
	if err != nil {
		return out, err
	}
	out.RequireApproval = approvalRequired(env)
	out.CanRequest = !plan.ConfigurationChanged && environmentAllowed(p, env, actor, "deploy")
	var now time.Time
	if err = s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return out, err
	}
	rows, err := s.db.Rows(ctx, `SELECT `+reviewColumns+` FROM release_plan_reviews WHERE project_id=$1 AND plan_id=$2 ORDER BY created_at DESC,id LIMIT 100`, projectID, planID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		r, e := scanReview(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, reviewState(r, p, plan, actor, now))
	}
	return out, rows.Err()
}
func (s *Service) reviewTargets(ctx context.Context, actor string, plan ReleasePlanDetail, authorize ReviewAuthorize) error {
	if authorize == nil {
		return fault.Invalid
	}
	for _, target := range plan.Snapshot.Targets {
		if err := authorize(ctx, actor, target.AssetID); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) RequestPlanReview(ctx context.Context, actor, projectID, planID string, in ReviewInput, authorize ReviewAuthorize) (PlanReview, error) {
	var out PlanReview
	p, err := s.access(ctx, actor, projectID, true)
	if err != nil {
		return out, err
	}
	if !ValidID(planID) || !ValidID(in.IdempotencyKey) || !artifactHash.MatchString(in.SnapshotSHA256) || !validReviewText(in.Reason, true) {
		return out, fault.Invalid
	}
	plan, err := s.ReleasePlan(ctx, actor, projectID, planID)
	if err != nil {
		return out, err
	}
	if err = s.AuthorizeEnvironment(ctx, actor, projectID, plan.Snapshot.Environment.ID, "deploy"); err != nil {
		return out, err
	}
	if err = s.reviewTargets(ctx, actor, plan, authorize); err != nil {
		return out, err
	}
	existing, e := scanReview(s.db.Row(ctx, `SELECT `+reviewColumns+` FROM release_plan_reviews WHERE project_id=$1 AND requester_id=$2 AND idempotency_key=$3`, projectID, actor, in.IdempotencyKey))
	if e == nil {
		if existing.PlanID != plan.ID || existing.SnapshotSHA256 != in.SnapshotSHA256 || existing.Reason != in.Reason {
			return out, fault.Conflict
		}
		return existing, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return out, e
	}
	if plan.ConfigurationChanged || plan.SnapshotSHA256 != in.SnapshotSHA256 {
		return out, fault.Conflict
	}
	var count int
	if err = s.db.Row(ctx, `SELECT count(*) FROM release_plan_reviews WHERE project_id=$1 AND plan_id=$2`, projectID, planID).Scan(&count); err != nil {
		return out, err
	}
	if count >= MaxPlanReviews {
		return out, fault.Conflict
	}
	return scanReview(s.db.Row(ctx, `INSERT INTO release_plan_reviews(project_id,plan_id,snapshot_sha256,project_version,requester_id,idempotency_key,reason) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING `+reviewColumns, projectID, planID, in.SnapshotSHA256, p.Version, actor, in.IdempotencyKey, in.Reason))
}
func (s *Service) DecidePlanReview(ctx context.Context, actor, projectID, planID, id string, in ReviewDecision, authorize ReviewAuthorize) (PlanReview, error) {
	var out PlanReview
	p, err := s.access(ctx, actor, projectID, true)
	if err != nil {
		return out, err
	}
	if !ValidID(planID) || !ValidID(id) || in.Version < 1 || !artifactHash.MatchString(in.SnapshotSHA256) || !validReviewText(in.Note, in.Decision == "rejected") || !contains([]string{"approved", "rejected", "cancelled"}, in.Decision) {
		return out, fault.Invalid
	}
	r, err := scanReview(s.db.Row(ctx, `SELECT `+reviewColumns+` FROM release_plan_reviews WHERE project_id=$1 AND plan_id=$2 AND id=$3 FOR UPDATE`, projectID, planID, id))
	if err != nil {
		return out, err
	}
	if r.Version != in.Version || r.State != "pending" || r.SnapshotSHA256 != in.SnapshotSHA256 {
		return out, fault.Conflict
	}
	if p.Archived {
		return out, fault.Conflict
	}
	var reviewer any
	if in.Decision == "cancelled" {
		if r.RequesterID != actor && p.AccessRole != "owner" {
			return out, fault.Denied
		}
	} else {
		if r.RequesterID == actor {
			return out, fault.Denied
		}
		plan, e := s.ReleasePlan(ctx, actor, projectID, planID)
		if e != nil {
			return out, e
		}
		var now time.Time
		if e = s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&now); e != nil {
			return out, e
		}
		if !now.Before(r.ExpiresAt) || r.ProjectVersion != p.Version || plan.ConfigurationChanged || plan.SnapshotSHA256 != r.SnapshotSHA256 {
			return out, fault.Conflict
		}
		if e = s.AuthorizeEnvironment(ctx, actor, projectID, plan.Snapshot.Environment.ID, "approve"); e != nil {
			return out, e
		}
		if e = s.AuthorizeEnvironment(ctx, r.RequesterID, projectID, plan.Snapshot.Environment.ID, "deploy"); e != nil {
			return out, e
		}
		if e = s.reviewTargets(ctx, r.RequesterID, plan, authorize); e != nil {
			return out, e
		}
		if e = s.reviewTargets(ctx, actor, plan, authorize); e != nil {
			return out, e
		}
		reviewer = actor
	}
	return scanReview(s.db.Row(ctx, `UPDATE release_plan_reviews SET state=$4,reviewer_id=$5,decision_note=$6,decided_at=clock_timestamp(),version=version+1 WHERE project_id=$1 AND plan_id=$2 AND id=$3 RETURNING `+reviewColumns, projectID, planID, id, in.Decision, reviewer, in.Note))
}

// ValidatePlanReview is called by the execution coordinator in the same
// transaction that claims a run. Approval never grants asset access by itself.
func (s *Service) ValidatePlanReview(ctx context.Context, actor, projectID, planID, reviewID string, authorize ReviewAuthorize) error {
	p, err := s.access(ctx, actor, projectID, false)
	if err != nil {
		return err
	}
	plan, err := s.ReleasePlan(ctx, actor, projectID, planID)
	if err != nil {
		return err
	}
	if plan.ConfigurationChanged {
		return fault.Conflict
	}
	if err = s.AuthorizeEnvironment(ctx, actor, projectID, plan.Snapshot.Environment.ID, "deploy"); err != nil {
		return err
	}
	if err = s.reviewTargets(ctx, actor, plan, authorize); err != nil {
		return err
	}
	if reviewID == "" && !approvalRequired(plan.Snapshot.Environment) {
		return nil
	}
	if !ValidID(reviewID) {
		return fault.Invalid
	}
	r, err := scanReview(s.db.Row(ctx, `SELECT `+reviewColumns+` FROM release_plan_reviews WHERE project_id=$1 AND plan_id=$2 AND id=$3`, projectID, planID, reviewID))
	if err != nil {
		return err
	}
	var now time.Time
	if err = s.db.Row(ctx, `SELECT clock_timestamp()`).Scan(&now); err != nil {
		return err
	}
	if r.State != "approved" || r.RequesterID != actor || r.ReviewerID == actor || r.ReviewerID == "" || r.ProjectVersion != p.Version || r.SnapshotSHA256 != plan.SnapshotSHA256 || !now.Before(r.ExpiresAt) {
		return fault.Conflict
	}
	if err = s.AuthorizeEnvironment(ctx, r.ReviewerID, projectID, plan.Snapshot.Environment.ID, "approve"); err != nil {
		return err
	}
	return s.reviewTargets(ctx, r.ReviewerID, plan, authorize)
}
