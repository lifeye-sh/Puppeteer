package projectrelease

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"puppeteer/backend/internal/platform/fault"
)

type PlanServiceGrantInput struct {
	Name         string `json:"name"`
	UnitID       string `json:"unitId"`
	SourcePlanID string `json:"sourcePlanId"`
	ClientID     string `json:"clientId"`
}
type PlanServiceGrant struct {
	PlanServiceGrantInput
	ID                                                string    `json:"id"`
	Enabled                                           bool      `json:"enabled"`
	Version                                           int64     `json:"version"`
	CreatedAt                                         time.Time `json:"createdAt"`
	ProjectID                                         string    `json:"-"`
	ActorID                                           string    `json:"-"`
	unitVersion, componentVersion, environmentVersion int64
	targetSHA256                                      string
	locked                                            bool
}
type PlanServiceGrants struct {
	Items     []PlanServiceGrant `json:"items"`
	CanManage bool               `json:"canManage"`
}

const serviceGrantColumns = `id,project_id,actor_id,name,coalesce(unit_id::text,''),coalesce(source_plan_id::text,''),coalesce(client_id::text,''),unit_version,component_version,environment_version,target_sha256,enabled,version,created_at`

func scanPlanServiceGrant(row scanner) (g PlanServiceGrant, err error) {
	err = row.Scan(&g.ID, &g.ProjectID, &g.ActorID, &g.Name, &g.UnitID, &g.SourcePlanID, &g.ClientID, &g.unitVersion, &g.componentVersion, &g.environmentVersion, &g.targetSHA256, &g.Enabled, &g.Version, &g.CreatedAt)
	return
}
func (s *Service) PlanServiceGrants(ctx context.Context, actor, project string) (PlanServiceGrants, error) {
	out := PlanServiceGrants{Items: []PlanServiceGrant{}}
	p, err := s.access(ctx, actor, project, false)
	if err != nil {
		return out, err
	}
	if p.AccessRole != "owner" {
		return out, fault.Denied
	}
	out.CanManage = true
	rows, err := s.db.Rows(ctx, "SELECT "+serviceGrantColumns+" FROM release_plan_service_grants WHERE project_id=$1 ORDER BY enabled DESC,created_at DESC,id LIMIT 100", project)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		g, e := scanPlanServiceGrant(rows)
		if e != nil {
			return out, e
		}
		out.Items = append(out.Items, g)
	}
	return out, rows.Err()
}

// Read only public eligibility for the submitted client UUID. Holding this row
// lets a rotation, scope change or disable serialize with the operation.
func (s *Service) serviceGrantClient(ctx context.Context, client string) error {
	var ok bool
	err := s.db.Row(ctx, `SELECT true FROM oauth_clients WHERE id=$1 AND enabled AND client_credentials AND 'service'=ANY(scopes) FOR SHARE`, client).Scan(&ok)
	if errors.Is(err, pgx.ErrNoRows) {
		return fault.Denied
	}
	return err
}

func (s *Service) CreatePlanServiceGrant(ctx context.Context, actor, project string, in PlanServiceGrantInput, authorize func(context.Context, string) error) (PlanServiceGrant, error) {
	var empty PlanServiceGrant
	if err := s.secretOwner(ctx, actor, project); err != nil {
		return empty, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if !validPromotionName(in.Name) || !ValidID(in.ClientID) || !ValidID(in.SourcePlanID) || !ValidID(in.UnitID) {
		return empty, fault.Invalid
	}
	if err := s.serviceGrantClient(ctx, in.ClientID); err != nil {
		return empty, err
	}
	var active int
	if err := s.db.Row(ctx, "SELECT count(*) FROM release_plan_service_grants WHERE project_id=$1 AND enabled", project).Scan(&active); err != nil {
		return empty, err
	}
	if active >= 32 {
		return empty, fault.Conflict
	}
	dest, err := s.promotionTarget(ctx, actor, project, in.UnitID, in.SourcePlanID, authorize)
	if err != nil {
		return empty, err
	}
	_, digest, err := snapshotDigest(dest)
	if err != nil {
		return empty, err
	}
	return scanPlanServiceGrant(s.db.Row(ctx, `INSERT INTO release_plan_service_grants(project_id,actor_id,name,client_id,unit_id,source_plan_id,unit_version,component_version,environment_version,target_sha256)
	VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING `+serviceGrantColumns, project, actor, in.Name, in.ClientID, in.UnitID, in.SourcePlanID, dest.Unit.Version, dest.Component.Version, dest.Environment.Version, digest))
}
func (s *Service) RevokePlanServiceGrant(ctx context.Context, actor, project, id string, version int64) (PlanServiceGrant, error) {
	var empty PlanServiceGrant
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
	g, err := scanPlanServiceGrant(s.db.Row(ctx, "UPDATE release_plan_service_grants SET enabled=false,version=version+1 WHERE project_id=$1 AND id=$2 AND enabled AND version=$3 RETURNING "+serviceGrantColumns, project, id, version))
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Conflict
	}
	return g, err
}
func (s *Service) QuarantinePlanServiceGrants(ctx context.Context) error {
	_, err := s.db.Exec(ctx, "UPDATE release_plan_service_grants SET enabled=false,version=version+1 WHERE enabled")
	return err
}

// clientID comes from an authenticated machine token. Look up only that
// client's grants and re-read after taking the same lock used for revocation.
func (s *Service) LockPlanServiceGrant(ctx context.Context, grantID, clientID string) (PlanServiceGrant, error) {
	var empty PlanServiceGrant
	if !s.db.InTransaction(ctx) || !ValidID(grantID) || !ValidID(clientID) {
		return empty, fault.Denied
	}
	var project, actor string
	err := s.db.Row(ctx, "SELECT project_id,actor_id FROM release_plan_service_grants WHERE id=$1 AND client_id=$2 AND enabled", grantID, clientID).Scan(&project, &actor)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Denied
	}
	if err != nil {
		return empty, err
	}
	p, err := s.access(ctx, actor, project, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Denied
	}
	if err != nil {
		return empty, err
	}
	if p.Archived || p.AccessRole != "owner" {
		return empty, fault.Denied
	}
	g, err := scanPlanServiceGrant(s.db.Row(ctx, "SELECT "+serviceGrantColumns+" FROM release_plan_service_grants WHERE id=$1 AND project_id=$2 AND client_id=$3 AND enabled", grantID, project, clientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Denied
	}
	if err != nil {
		return empty, err
	}
	if err = s.serviceGrantClient(ctx, g.ClientID); err != nil {
		return empty, err
	}
	g.locked = true
	return g, nil
}
func (s *Service) DeliverPlanServiceGrant(ctx context.Context, g PlanServiceGrant, idempotencyKey string, authorize func(context.Context, string) error) (PromotionDraftReceipt, error) {
	if !s.db.InTransaction(ctx) || !g.locked {
		return PromotionDraftReceipt{}, fault.Denied
	}
	if !ValidID(idempotencyKey) || idempotencyKey != strings.ToLower(idempotencyKey) {
		return PromotionDraftReceipt{}, fault.Invalid
	}
	binding := promotionDeliveryBinding{
		id:                 g.ID,
		projectID:          g.ProjectID,
		actorID:            g.ActorID,
		unitID:             g.UnitID,
		sourcePlanID:       g.SourcePlanID,
		targetSHA256:       g.targetSHA256,
		unitVersion:        g.unitVersion,
		componentVersion:   g.componentVersion,
		environmentVersion: g.environmentVersion,
	}
	requestSHA256 := fmt.Sprintf("%x", sha256.Sum256([]byte(idempotencyKey)))
	return s.deliverFixedPromotion(ctx, binding, serviceGrantLedger, idempotencyKey, requestSHA256, authorize)
}
