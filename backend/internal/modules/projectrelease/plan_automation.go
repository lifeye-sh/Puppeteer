package projectrelease

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"puppeteer/backend/internal/platform/fault"
)

func validPromotionName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 && strings.IndexFunc(name, unicode.IsControl) < 0
}

// A rule fixes both snapshots when configured. A verified deployment receipt
// can arrive later, but a changed target or source always needs a new rule.
func (s *Service) promotionTarget(ctx context.Context, actor, project, unitID, sourcePlanID string, authorize func(context.Context, string) error) (PlanSnapshot, error) {
	var empty PlanSnapshot
	source, err := s.ReleasePlan(ctx, actor, project, sourcePlanID)
	if err != nil {
		return empty, err
	}
	snap := source.Snapshot
	if err = s.AuthorizeEnvironment(ctx, actor, project, snap.Environment.ID, "deploy"); err != nil {
		return empty, err
	}
	dest, err := s.capturePlan(ctx, actor, project, unitID, source.ReleaseVersionID, snap.ManifestSHA256, snap.Artifact)
	if err != nil {
		return empty, err
	}
	if err = s.AuthorizeEnvironment(ctx, actor, project, dest.Environment.ID, "configure"); err != nil {
		return empty, err
	}
	if source.ConfigurationChanged || (snap.Environment.Tier != "test" && snap.Environment.Tier != "staging") ||
		dest.Environment.Tier != "production" || dest.Unit.ComponentID != snap.Unit.ComponentID ||
		dest.Unit.ArtifactID != snap.Artifact.ArtifactID || dest.Unit.TargetOS != snap.Unit.TargetOS ||
		dest.Unit.TargetArch != snap.Unit.TargetArch || dest.Unit.Mode != snap.Unit.Mode ||
		runtimePackage(snap) || runtimePackage(dest) || len(dest.Targets) == 0 || len(snap.Targets) == 0 {
		return empty, ErrPromotionUnverified
	}
	if authorize == nil {
		return empty, fault.Invalid
	}
	for _, targets := range [][]PlanTarget{snap.Targets, dest.Targets} {
		for _, t := range targets {
			if err = authorize(ctx, t.AssetID); err != nil {
				return empty, err
			}
		}
	}
	return dest, nil
}

type PromotionDraftReceipt struct {
	PlanID   string `json:"planId"`
	Replayed bool   `json:"replayed"`
}

type promotionDeliveryBinding struct {
	id, projectID, actorID, unitID, sourcePlanID, targetSHA256 string
	unitVersion, componentVersion, environmentVersion          int64
}
type promotionLedger struct{ prefix, lookup, insert string }

var webhookLedger = promotionLedger{
	"wh-",
	"SELECT body_sha256,plan_id FROM release_plan_hook_deliveries WHERE hook_id=$1 AND delivery_id=$2",
	"INSERT INTO release_plan_hook_deliveries(hook_id,project_id,delivery_id,plan_id,body_sha256) VALUES($1,$2,$3,$4,$5)",
}
var serviceGrantLedger = promotionLedger{
	"svc-",
	"SELECT request_sha256,plan_id FROM release_plan_service_deliveries WHERE grant_id=$1 AND delivery_id=$2",
	"INSERT INTO release_plan_service_deliveries(grant_id,project_id,delivery_id,plan_id,request_sha256) VALUES($1,$2,$3,$4,$5)",
}

func (s *Service) deliverFixedPromotion(ctx context.Context, h promotionDeliveryBinding, ledger promotionLedger, deliveryID, bodySHA256 string, authorize func(context.Context, string) error) (PromotionDraftReceipt, error) {
	var out PromotionDraftReceipt
	dest, err := s.promotionTarget(ctx, h.actorID, h.projectID, h.unitID, h.sourcePlanID, authorize)
	if err != nil {
		return out, err
	}
	_, digest, err := snapshotDigest(dest)
	if err != nil {
		return out, err
	}
	if h.targetSHA256 != digest {
		return out, fault.Conflict
	}
	var oldDigest string
	var oldPlan *string
	err = s.db.Row(ctx, ledger.lookup, h.id, deliveryID).Scan(&oldDigest, &oldPlan)
	if err == nil {
		if oldDigest != bodySHA256 || oldPlan == nil {
			return out, fault.Conflict
		}
		return PromotionDraftReceipt{PlanID: *oldPlan, Replayed: true}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	name := ledger.prefix + fmt.Sprintf("%x", sha256.Sum256([]byte(h.id+"\n"+deliveryID)))[:48]
	in := ReleasePlanInput{Name: name, UnitID: h.unitID, ReleaseVersionID: dest.ReleaseVersionID, ManifestSHA256: dest.ManifestSHA256, UnitVersion: h.unitVersion, ComponentVersion: h.componentVersion, EnvironmentVersion: h.environmentVersion, PromotionSourcePlanID: h.sourcePlanID}
	plan, err := s.CreateReleasePlan(ctx, h.actorID, h.projectID, in, authorize)
	if err != nil {
		return out, err
	}
	if plan.SnapshotSHA256 != h.targetSHA256 {
		return out, fault.Conflict
	}
	_, err = s.db.Exec(ctx, ledger.insert, h.id, h.projectID, deliveryID, plan.ID, bodySHA256)
	return PromotionDraftReceipt{PlanID: plan.ID}, err
}
