package application

import (
	"context"
	"encoding/json"
	"net/http"

	"puppeteer/backend/internal/modules/projectrelease"
)

// The rollout evidence view checks the current instance revision, runner, plan
// hash and artifact hash. A run enrolled in a rollout also needs final acceptance.
// Return one fixed plan per environment. Several units can share an environment.
const projectReleaseOverviewSQL = `
WITH verified_targets AS (
 SELECT ev.plan_id,ev.asset_id,
        max(greatest(coalesce(f.ended_at,s.ended_at,w.updated_at),accepted.stamp)) AS checked_at
 FROM release_rollout_run_evidence ev
 LEFT JOIN release_file_runs f ON f.project_id=ev.project_id AND f.id=ev.id
 LEFT JOIN release_service_runs s ON s.project_id=ev.project_id AND s.id=ev.id
 LEFT JOIN release_windows_runs w ON w.project_id=ev.project_id AND w.id=ev.id
 LEFT JOIN release_rollout_targets rt ON rt.project_id=ev.project_id AND rt.run_id=ev.id
 LEFT JOIN release_rollouts ro ON ro.project_id=rt.project_id AND ro.id=rt.rollout_id
 LEFT JOIN LATERAL (SELECT re.created_at AS stamp FROM release_rollout_events re
                    WHERE re.rollout_id=ro.id AND re.action='advance' AND re.batch=ro.batch
                    ORDER BY re.id DESC LIMIT 1) accepted ON ro.state='succeeded'
 WHERE ev.project_id=$1 AND ev.installed AND ev.reservation IS NULL
   AND (w.id IS NULL OR w.prepared IS NOT NULL)
   AND (rt.rollout_id IS NULL OR (ro.state='succeeded' AND accepted.stamp IS NOT NULL))
 GROUP BY ev.plan_id,ev.asset_id
), complete AS (
 SELECT t.plan_id,max(v.checked_at) AS checked_at
 FROM release_plan_targets t
 LEFT JOIN verified_targets v USING(plan_id,asset_id)
 WHERE t.project_id=$1
 GROUP BY t.plan_id HAVING count(*)=count(v.checked_at)
), latest AS (
 SELECT DISTINCT ON (p.environment_id) p.environment_id AS "environmentId",p.unit_id AS "unitId",
        p.snapshot#>>'{unit,name}' AS "unitName",p.id AS "planId",p.name AS "planName",
        v.name AS version,c.checked_at AS "checkedAt"
 FROM complete c JOIN release_plans p ON p.project_id=$1 AND p.id=c.plan_id
 JOIN release_versions v ON (v.project_id,v.id)=(p.project_id,p.release_version_id)
 WHERE coalesce(p.snapshot#>>'{runtime,deployment,systemd,environmentOnly}','false')<>'true'
   AND coalesce(p.snapshot#>>'{runtime,deployment,windowsService,runtimeConsumerUnit}','')=''
 ORDER BY p.environment_id,c.checked_at DESC,p.id
), pending AS (
 SELECT r.id AS "reviewId",p.id AS "planId",p.name AS "planName",p.unit_id AS "unitId",e.name AS environment,
        r.expires_at AS "expiresAt",count(*) OVER () AS total
 FROM release_plan_reviews r JOIN release_plans p ON (p.project_id,p.id)=(r.project_id,r.plan_id)
 JOIN release_environments e ON (e.project_id,e.id)=(p.project_id,p.environment_id)
 WHERE r.project_id=$1 AND NOT $5::boolean AND r.state='pending' AND r.expires_at>now()
   AND r.project_version=$2 AND r.snapshot_sha256=p.snapshot_sha256 AND r.requester_id<>$3::uuid
   AND ($4::boolean OR (e.access_policy->'approve') ? ($3::uuid)::text)
 ORDER BY r.expires_at,r.id LIMIT 5
)
SELECT coalesce((SELECT jsonb_agg(to_jsonb(latest) ORDER BY "checkedAt" DESC,"planId") FROM latest),'[]'),
       coalesce((SELECT jsonb_agg(to_jsonb(pending)-'total' ORDER BY "expiresAt","planId") FROM pending),'[]'),
       coalesce((SELECT max(total) FROM pending),0)`

func (a *App) projectReleaseOverview(w http.ResponseWriter, r *http.Request) error {
	user, err := a.require(r, "project.manage")
	if err != nil {
		return err
	}
	var result struct {
		Verified     json.RawMessage `json:"verified"`
		Pending      json.RawMessage `json:"pending"`
		PendingCount int             `json:"pendingCount"`
	}
	err = a.db.Within(r.Context(), func(ctx context.Context) error {
		project, err := projectrelease.New(a.db).Get(ctx, user.ID, r.PathValue("id"))
		if err != nil {
			return err
		}
		return a.db.Row(ctx, projectReleaseOverviewSQL, project.ID, project.Version, user.ID,
			project.AccessRole == "owner", project.Archived).Scan(&result.Verified, &result.Pending, &result.PendingCount)
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
	return nil
}
