package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"puppeteer/backend/internal/modules/projectrelease"
	"puppeteer/backend/internal/platform/fault"
)

type windowsInstallerDefinition struct {
	Format         string    `json:"format"`
	ProjectID      string    `json:"projectId"`
	UnitID         string    `json:"unitId"`
	PlanID         string    `json:"planId"`
	SnapshotSHA256 string    `json:"snapshotSha256"`
	AssetID        string    `json:"assetId"`
	TargetArch     string    `json:"targetArch"`
	ArtifactID     string    `json:"artifactId"`
	ArtifactSHA256 string    `json:"artifactSha256"`
	ReviewID       string    `json:"reviewId,omitempty"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

func (a *App) exportWindowsInstallerDefinition(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Cache-Control", "no-store")
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	id, planID := r.PathValue("id"), r.PathValue("planId")
	assetID, reviewID := r.URL.Query().Get("assetId"), r.URL.Query().Get("reviewId")
	if !projectrelease.ValidID(assetID) {
		return fault.Invalid
	}
	service := projectrelease.New(a.db)
	var out windowsInstallerDefinition
	var download []byte
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		authorize := projectrelease.ReviewAuthorize(a.projectProbeAuthorization(sourceIP(r)))
		if err := service.ValidatePlanReview(ctx, user.ID, id, planID, reviewID, authorize); err != nil {
			return err
		}
		plan, err := service.ReleasePlan(ctx, user.ID, id, planID)
		if err != nil {
			return err
		}
		s := plan.Snapshot
		if s.Unit.TargetOS != "windows" || (s.Unit.Mode != "files" && s.Unit.Mode != "desktop") || len(s.Variables) != 0 {
			return fault.Conflict
		}
		expires := time.Now().UTC().Add(15 * time.Minute)
		if reviewID != "" {
			reviews, err := service.PlanReviews(ctx, user.ID, id, planID)
			if err != nil {
				return err
			}
			found := false
			for _, review := range reviews.Items {
				if review.ID == reviewID {
					found = true
					if review.ExpiresAt.Before(expires) {
						expires = review.ExpiresAt
					}
					break
				}
			}
			if !found {
				return fault.Conflict
			}
		}
		for _, target := range s.Targets {
			if target.AssetID == assetID {
				if err = a.allowDesktopBatchTarget(ctx, planID, assetID, time.Time{}); err != nil {
					return err
				}
				out = windowsInstallerDefinition{
					Format: "nt-windows-installer-v1", ProjectID: s.ProjectID, UnitID: plan.UnitID, PlanID: plan.ID,
					SnapshotSHA256: plan.SnapshotSHA256, AssetID: assetID, TargetArch: s.Unit.TargetArch,
					ArtifactID: s.Artifact.ArtifactID, ArtifactSHA256: s.Artifact.SHA256, ReviewID: reviewID, ExpiresAt: expires,
				}
				download, err = json.MarshalIndent(out, "", "  ")
				if err != nil {
					return err
				}
				download = append(download, '\n')
				sum := sha256.Sum256(download)
				if _, err = a.db.Exec(ctx, `DELETE FROM release_installer_definitions d WHERE d.project_id=$1 AND expires_at<clock_timestamp() AND NOT EXISTS(SELECT 1 FROM release_installer_observations o WHERE o.definition_sha256=d.digest)`, id); err != nil {
					return err
				}
				if _, err = a.db.Exec(ctx, `INSERT INTO release_installer_definitions(digest,project_id,plan_id,asset_id,actor_id,review_id,expires_at) VALUES($1,$2,$3,$4,$5,NULLIF($6,'')::uuid,$7) ON CONFLICT(digest) DO NOTHING`, hex.EncodeToString(sum[:]), id, planID, assetID, user.ID, reviewID, expires); err != nil {
					return err
				}
				return a.audit.Detail(ctx, user.ID, "project.windows-installer.export", requestID(r), sourceIP(r),
					map[string]string{"projectId": id, "planId": planID, "assetId": assetID, "reviewId": reviewID})
			}
		}
		return fault.Invalid
	})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Disposition", `attachment; filename="windows-installer-`+out.PlanID+`.json"`)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, err = w.Write(download)
	return err
}
