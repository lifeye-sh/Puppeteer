package application

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"net/http"
	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
	"time"
)

// A desktop must claim a live, matching action before starting a process or
// enabling login startup. A local challenge file alone cannot authorize either.
func (a *App) claimDesktopAction(w http.ResponseWriter, r *http.Request) error {
	var proof desktopEvidence
	if e := decode(w, r, &proof); e != nil {
		return e
	}
	claim, e := proof.observation()
	if e != nil {
		return e
	}
	if claim.Operation == "" || claim.State != "claim" || claim.ProjectID != r.PathValue("id") || claim.PlanID != r.PathValue("planId") {
		return fault.Invalid
	}
	var confirmed desktopChallenge
	e = a.db.Within(r.Context(), func(ctx context.Context) error {
		var der, raw []byte
		var actor, review, ip string
		var now time.Time
		e := a.db.Row(ctx, `SELECT public_key,challenge,operator_id,COALESCE(review_id::text,''),request_ip,clock_timestamp() FROM release_desktop_challenges
 WHERE id=$1 AND project_id=$2 AND plan_id=$3 AND claimed_at IS NULL AND observed_at IS NULL AND expires_at>clock_timestamp() FOR UPDATE`, claim.ChallengeID, claim.ProjectID, claim.PlanID).Scan(&der, &raw, &actor, &review, &ip, &now)
		if errors.Is(e, pgx.ErrNoRows) {
			return fault.Conflict
		}
		if e != nil {
			return e
		}
		if e = json.Unmarshal(raw, &confirmed); e != nil {
			return e
		}
		bound := claim.desktopChallenge
		bound.Format = desktopChallengeFormat
		bound.IssuedAt = bound.IssuedAt.UTC()
		bound.ExpiresAt = bound.ExpiresAt.UTC()
		if bound != confirmed || claim.ObservedAt.Before(confirmed.IssuedAt) || !claim.ObservedAt.Before(confirmed.ExpiresAt) || claim.ObservedAt.After(now.Add(30*time.Second)) {
			return fault.Denied
		}
		key, e := desktopPublicKey(der)
		if e != nil {
			return e
		}
		sum := sha256.Sum256(proof.Payload)
		if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], proof.Signature) != nil {
			return fault.Denied
		}
		svc := projectrelease.New(a.db)
		if e = svc.ValidatePlanReview(ctx, actor, claim.ProjectID, claim.PlanID, review, projectrelease.ReviewAuthorize(a.projectProbeAuthorization(ip))); e != nil {
			return e
		}
		if e = a.allowDesktopBatchTarget(ctx, claim.PlanID, claim.AssetID, confirmed.IssuedAt); e != nil {
			return e
		}
		tag, e := a.db.Exec(ctx, "UPDATE release_desktop_challenges SET claimed_at=clock_timestamp() WHERE id=$1 AND expires_at>clock_timestamp()", claim.ChallengeID)
		if e != nil {
			return e
		}
		if tag.RowsAffected() != 1 {
			return fault.Conflict
		}
		return a.audit.Detail(ctx, actor, "project.desktop-session.claimed", requestID(r), sourceIP(r), map[string]string{"projectId": claim.ProjectID, "planId": claim.PlanID, "challengeId": claim.ChallengeID, "assetId": claim.AssetID, "operation": claim.Operation})
	})
	if e != nil {
		return e
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, confirmed)
	return nil
}
