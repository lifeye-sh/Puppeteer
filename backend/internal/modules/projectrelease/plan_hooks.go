package projectrelease

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"puppeteer/backend/internal/platform/fault"
)

type PlanWebhookInput struct {
	Name          string `json:"name"`
	UnitID        string `json:"unitId"`
	SourcePlanID  string `json:"sourcePlanId"`
	SecretID      string `json:"secretId"`
	SecretVersion int64  `json:"secretVersion"`
}

type PlanWebhook struct {
	PlanWebhookInput
	ID                 string    `json:"id"`
	Enabled            bool      `json:"enabled"`
	Version            int64     `json:"version"`
	CreatedAt          time.Time `json:"createdAt"`
	ActorID            string    `json:"-"`
	ProjectID          string    `json:"-"`
	unitVersion        int64
	componentVersion   int64
	environmentVersion int64
	targetSHA256       string
}

type PlanWebhooks struct {
	Items     []PlanWebhook `json:"items"`
	CanManage bool          `json:"canManage"`
}

type PlanWebhookResult = PromotionDraftReceipt

const planHookColumns = `id,project_id,actor_id,name,coalesce(unit_id::text,''),coalesce(source_plan_id::text,''),coalesce(secret_id::text,''),secret_version,enabled,version,created_at,unit_version,component_version,environment_version,target_sha256`

func scanPlanHook(row scanner) (h PlanWebhook, err error) {
	err = row.Scan(&h.ID, &h.ProjectID, &h.ActorID, &h.Name, &h.UnitID, &h.SourcePlanID, &h.SecretID, &h.SecretVersion, &h.Enabled, &h.Version, &h.CreatedAt, &h.unitVersion, &h.componentVersion, &h.environmentVersion, &h.targetSHA256)
	return
}

func (s *Service) PlanWebhooks(ctx context.Context, actor, project string) (PlanWebhooks, error) {
	out := PlanWebhooks{Items: []PlanWebhook{}}
	p, err := s.access(ctx, actor, project, false)
	if err != nil {
		return out, err
	}
	if p.AccessRole != "owner" {
		return out, fault.Denied
	}
	out.CanManage = true
	rows, err := s.db.Rows(ctx, `SELECT `+planHookColumns+` FROM release_plan_hooks WHERE project_id=$1 ORDER BY enabled DESC,created_at DESC,id LIMIT 100`, project)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		h, err := scanPlanHook(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, h)
	}
	return out, rows.Err()
}

func (s *Service) CreatePlanWebhook(ctx context.Context, actor, project string, in PlanWebhookInput, key []byte, authorize func(context.Context, string) error) (PlanWebhook, error) {
	var empty PlanWebhook
	if err := s.secretOwner(ctx, actor, project); err != nil {
		return empty, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if !validPromotionName(in.Name) ||
		!ValidID(in.UnitID) || !ValidID(in.SourcePlanID) || !ValidID(in.SecretID) || in.SecretVersion < 1 {
		return empty, fault.Invalid
	}
	var count int
	if err := s.db.Row(ctx, "SELECT count(*) FROM release_plan_hooks WHERE project_id=$1 AND enabled", project).Scan(&count); err != nil {
		return empty, err
	}
	if count >= 32 {
		return empty, fault.Conflict
	}
	if err := s.checkSecretReference(ctx, project, in.SecretID, in.SecretVersion, pgx.ErrNoRows, "legacy", "webhook"); err != nil {
		return empty, err
	}
	plain, err := s.openProjectSecret(ctx, project, in.SecretID, in.SecretVersion, key)
	if err != nil {
		return empty, err
	}
	size := len(plain)
	clear(plain)
	if size < 32 {
		return empty, fault.Invalid
	}
	dest, err := s.promotionTarget(ctx, actor, project, in.UnitID, in.SourcePlanID, authorize)
	if err != nil {
		return empty, err
	}
	_, digest, err := snapshotDigest(dest)
	if err != nil {
		return empty, err
	}
	return scanPlanHook(s.db.Row(ctx, `INSERT INTO release_plan_hooks(project_id,actor_id,name,unit_id,source_plan_id,secret_id,secret_version,unit_version,component_version,environment_version,target_sha256)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING `+planHookColumns, project, actor, in.Name, in.UnitID, in.SourcePlanID, in.SecretID, in.SecretVersion, dest.Unit.Version, dest.Component.Version, dest.Environment.Version, digest))
}

func (s *Service) DisablePlanWebhook(ctx context.Context, actor, project, id string, version int64) (PlanWebhook, error) {
	var empty PlanWebhook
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
	h, err := scanPlanHook(s.db.Row(ctx, "UPDATE release_plan_hooks SET enabled=false,version=version+1 WHERE project_id=$1 AND id=$2 AND enabled AND version=$3 RETURNING "+planHookColumns, project, id, version))
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Conflict
	}
	return h, err
}

func (s *Service) QuarantinePlanWebhooks(ctx context.Context) error {
	_, err := s.db.Exec(ctx, "UPDATE release_plan_hooks SET enabled=false,version=version+1 WHERE enabled")
	return err
}

// Authenticate before taking the project write lock. Only the immutable hook
// identity is used later; the enabled state is checked again under that lock.
func (s *Service) AuthenticatePlanWebhook(ctx context.Context, id string, signed, signature, key []byte) (PlanWebhook, error) {
	var empty PlanWebhook
	h, err := scanPlanHook(s.db.Row(ctx, "SELECT "+planHookColumns+" FROM release_plan_hooks WHERE id=$1 AND enabled", id))
	if errors.Is(err, pgx.ErrNoRows) {
		return empty, fault.Denied
	}
	if err != nil {
		return empty, err
	}
	plain, err := s.openProjectSecret(ctx, h.ProjectID, h.SecretID, h.SecretVersion, key)
	if err != nil {
		return empty, err
	}
	mac := hmac.New(sha256.New, plain)
	clear(plain)
	mac.Write(signed)
	if !hmac.Equal(mac.Sum(nil), signature) {
		return empty, fault.Denied
	}
	return h, nil
}

// lockedPlanWebhook values can only be obtained after successful authentication
// and a second check under the same project lock used by disable and archive.
type lockedPlanWebhook struct{ PlanWebhook }

func (s *Service) LockPlanWebhook(ctx context.Context, h PlanWebhook) (lockedPlanWebhook, error) {
	var out lockedPlanWebhook
	if err := s.secretOwner(ctx, h.ActorID, h.ProjectID); err != nil {
		return out, err
	}
	current, err := scanPlanHook(s.db.Row(ctx, "SELECT "+planHookColumns+" FROM release_plan_hooks WHERE project_id=$1 AND id=$2 AND enabled AND version=$3", h.ProjectID, h.ID, h.Version))
	if errors.Is(err, pgx.ErrNoRows) {
		return out, fault.Denied
	}
	if err != nil {
		return out, err
	}
	return lockedPlanWebhook{current}, nil
}

func (s *Service) DeliverPlanWebhook(ctx context.Context, h lockedPlanWebhook, deliveryID, bodySHA256 string, authorize func(context.Context, string) error) (PlanWebhookResult, error) {
	binding := promotionDeliveryBinding{
		id:                 h.ID,
		projectID:          h.ProjectID,
		actorID:            h.ActorID,
		unitID:             h.UnitID,
		sourcePlanID:       h.SourcePlanID,
		targetSHA256:       h.targetSHA256,
		unitVersion:        h.unitVersion,
		componentVersion:   h.componentVersion,
		environmentVersion: h.environmentVersion,
	}
	return s.deliverFixedPromotion(ctx, binding, webhookLedger, deliveryID, bodySHA256, authorize)
}
